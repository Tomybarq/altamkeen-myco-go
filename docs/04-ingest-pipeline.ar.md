# القسم 3: خط الإدخال Postgres → ClickHouse (مسودة البوابة C)

> لم يُشغَّل أي شيء على خوادم حقيقية بعد. أول تشغيل وقياس فعلي في البوابة D.

## 0. ملخص المعمارية

```
Postgres 16 ──(pgoutput, slot altamkeen_cdc, publication بأعمدة محددة)──> Debezium (موصل واحد)
   │  جداول الحالة  → ExtractNewRecordState → altamkeen.cdc.public.<table>
   │  outbox_events → Outbox EventRouter    → altamkeen.events.{bond,payment,commission}
   ▼
Kafka (KRaft)
   ├─ altamkeen.cdc.*     → ClickHouse Kafka Connect Sink (at-least-once) → stg_* → MV → dim_* / raw_*
   └─ altamkeen.events.* + cdc.audit_logs → المُدخِل goisan ingest:events (Go, effectively-once) → fact_* → MV → agg_*
```

مساران بضمانين مختلفين عن قصد:

| المسار | الجداول | الضمان | لماذا يكفي |
|---|---|---|---|
| CDC حالة | dim_*, raw_* | at-least-once | ReplacingMergeTree بإصدار = LSN؛ التكرار أو الترتيب المعكوس لا يغيّر الحالة النهائية |
| أحداث | fact_*, agg_*, fact_audit | effectively-once | الـ MV تجمع عند الإدخال، فأي تكرار يضاعف المبالغ؛ لذلك نزيل التكرار قبل الإدخال |

## 1. المصدر: Postgres و Debezium

- الإعدادات: `deploy/postgres/postgresql.cdc.conf` (`wal_level=logical`, `max_slot_wal_keep_size=50GB` لحماية القرص).
- الترحيل `0016_cdc_support`: جدول `debezium_heartbeat`، جدول `debezium_signal`، جدول `etl_cursors`، و publication `altamkeen_cdc`.
- **Publication بقوائم أعمدة (PG15+)**: البيانات الشخصية لا تغادر Postgres أصلًا، فلا تصل لـ Kafka ولا ClickHouse. المستبعد: أسماء المتبرعين والمسوقين، جهات الاتصال، السجل التجاري، IP و user_agent و changes في التدقيق، ملاحظات الاسترداد. جداول `users` و `donor_contacts` و `data_processing_consents` غير منشورة إطلاقًا.
- `publish_via_partition_root = true`: الجداول المجزأة (payments, audit_logs, outbox_events) تظهر كموضوع واحد باسم الجدول الأب.
- **REPLICA IDENTITY**: `DEFAULT` (المفتاح الأساسي) لكل الجداول. لا نحتاج `FULL` لأن كل التحديثات ترسل الصف الجديد كاملًا (ضمن قائمة الأعمدة)، والحذف الفعلي ممنوع على الجداول المالية، والحذف الناعم تحديث عادي.
- موصل واحد = slot واحد (`deploy/connect/debezium-postgres.json`):
  - `snapshot.mode=initial` مع استبعاد outbox و heartbeat من اللقطة الأولى.
  - Heartbeat كل 10 ثوانٍ يكتب في `debezium_heartbeat`، فيتقدم الـ slot حتى في الهدوء، ويصبح مسبارًا لزمن التأخر من طرف لطرف.
  - Signal table لتنفيذ incremental snapshot (الإكمال الخلفي وإصلاح الانحراف) دون إيقاف.
  - Predicates: الـ EventRouter على outbox فقط، و unwrap على الباقي (يضيف `__lsn`, `__source_ts_ms`, `__deleted`).
- تسمية المواضيع: `altamkeen.cdc.public.<table>` و `altamkeen.events.<aggregate_type>` و `altamkeen.dlq.{cdc,events}`. الأقسام والاحتفاظ في `deploy/kafka/topics.sh` (الأبعاد compacted، المالية 7 أيام، DLQ 30 يومًا).

## 2. صيغة الرسائل وتطور المخطط

- **JSON بلا schema registry** في v1. السبب: الحجم المتوقع صغير (50 مليون سند/سنة ≈ 1.6 رسالة/ث متوسطًا، وذروة رمضان ×100 ≈ 160/ث)، و Go و ClickHouse يقرآن JSON مباشرة. ننتقل إلى Avro + Registry إذا تجاوزنا 50 ألف رسالة/ث.
- عقود الأحداث في `contracts/events/*.v1.schema.json` (bond, payment, commission)، بحمولة **مسطحة** بأسماء أعمدة الحقائق (تعديل على عقد القسم 2 المتداخل). اختبار عقد في CI يتحقق أن ما يكتبه التطبيق يطابق المخطط.
- `schema_version` في كل حدث. المُدخِل يدعم الإصدار الحالي والسابق. أي تغيير كاسر = إصدار جديد، لا تعديل.
- **سياسة انحراف المخطط (CDC):**
  - إضافة عمود في Postgres: آمنة، الـ sink يتجاهل الحقول المجهولة (`input_format_skip_unknown_fields=1`). لاستخدامها: ترحيل ClickHouse أولًا، ثم تحديث قائمة أعمدة الـ publication.
  - حذف أو إعادة تسمية أو تغيير نوع: ممنوع مباشرة على جدول منشور. نمط expand/contract: عمود جديد، كتابة مزدوجة، ترحيل CH، حذف القديم بعد إصدارين.
  - فاحص ترحيلات في CI يرفض `DROP COLUMN` / `RENAME` / `ALTER TYPE` على جدول منشور دون تعليق `-- cdc:contract-approved`.

## 3. المُدخِل `goisan ingest:events` (Go، يُبنى في القسم 6)

مواصفة فقط الآن، الكود بعد البوابات. يستهلك `altamkeen.events.{bond,payment,commission}` و `altamkeen.cdc.public.audit_logs`.

الخوارزمية لكل قسم Kafka:
1. يقرأ دفعة (حتى 5000 رسالة أو 500ms).
2. يتحقق من المخطط والمجاميع (مجموع allocations = مبلغ السند). الفاشل يذهب إلى `altamkeen.dlq.events` مع سبب الخطأ، ولا يوقف القسم.
3. **إزالة تكرار المصدر:** `SET NX` في Redis لكل `event_id` (TTL 8 أيام > احتفاظ Kafka 7 أيام). المكرر يُسقَط ويُعدّ في `altamkeen_ingest_duplicates_total`.
4. يحفظ «الدفعة المعلقة» (topic, partition, offset_from, offset_to) في Redis قبل الإدخال.
5. يدخل في ClickHouse مع `insert_deduplication_token = topic:partition:from-to` و `deduplicate_blocks_in_dependent_materialized_views=1`.
6. يحذف الدفعة المعلقة، ثم يثبّت الـ offset.

سيناريوهات الانهيار:
- بعد الإدخال وقبل تثبيت الـ offset: يعيد بناء نفس المدى من سجل الدفعة المعلقة، نفس الـ token، فيرفض ClickHouse الكتلة المكررة، وكذلك الـ MVs.
- Debezium يعيد إرسال أحداث بعد إعادة تشغيل (at-least-once من المصدر): offsets جديدة لكن نفس `event_id`، فيسقطها Redis.
- **`event_id` حتمي:** `UUIDv5(ns, "{aggregate}:{id}:{event_type}")` بدل UUIDv7، لأن كل (سند، نوع حدث) يقع مرة واحدة. هذا يجعل الإكمال الخلفي والبث المباشر يتشاركان المعرّف نفسه، فلا تكرار بينهما.
- فقدان Redis (حالة نادرة، AOF كل ثانية): خط الدفاع التالي R1 الليلية وإعادة بناء القسم.

الحقائق صارت `ReplacingMergeTree` مع `non_replicated_deduplication_window = 10000` (في الإنتاج Replicated بنافذة مكافئة)، و `event_date` بقيمة افتراضية `toDate(event_at, 'Asia/Riyadh')`.

## 4. مسار الدفعات (Batch ETL)

| المهمة | الإيقاع | المؤشر (watermark) | تزايدي/كامل |
|---|---|---|---|
| أسعار الصرف → `fx_rates` | يوميًا 06:00 الرياض | `etl_cursors.job='fx_daily'` = آخر تاريخ محمّل | تزايدي، مع إعادة آخر 3 أيام (تصحيحات المصدر) |
| إصلاح انحراف الأبعاد | أسبوعيًا، الجمعة 03:00 | signal لـ Debezium | لقطة تزايدية كاملة للأبعاد؛ آمنة لأن LSN الأحدث يفوز |
| إكمال خلفي للأحداث `goisan analytics:backfill` | عند الطلب | `etl_cursors` = (association_id, id) آخر صف | keyset بدفعات 10 آلاف من نسخة القراءة، خارج الذروة |
| تحقق R1 | يوميًا 02:00 الرياض | آخر 35 يومًا | داخل ClickHouse فقط |

**إجراء الإكمال الخلفي:** يقرأ السندات والبنود بمفتاح keyset (ليس تجميعًا، فلا يخالف قاعدة «لا تحليلات على Postgres»)، يولّد أحداث issued/paid/cancelled/refunded بمعرّفات UUIDv5 نفسها، ويرسلها إلى موضوع الأحداث نفسه. المُدخِل يزيل التكرار مع البث المباشر. يُستأنف من المؤشر بعد أي انقطاع.

## 5. اتفاقيات حداثة البيانات (SLA)

| الجدول | الهدف p95 | تحذير | حرج | يُقاس بـ |
|---|---|---|---|---|
| fact_bond_events, fact_payment_outcomes, agg_* المرتبطة | ≤ 5 ث | > 5 ث لـ 10 د | > 120 ث | `altamkeen_ingest_event_lag_seconds` |
| fact_commission_events | ≤ 30 ث | > 30 ث | > 120 ث | نفسه |
| fact_audit | ≤ 60 ث | > 60 ث | > 300 ث | نفسه |
| raw_* | ≤ 30 ث | > 60 ث | > 300 ث | `altamkeen_cdc_heartbeat_age_seconds` |
| dim_* + القواميس | ≤ 60 ث + عمر القاموس 120 ث ≈ 3 د | — | > 10 د | heartbeat + عمر القاموس |
| fx_rates | بحلول 07:00 يوميًا | > 30 ساعة | — | `altamkeen_fx_rates_age_hours` |

الملخصات اليومية تُحدَّث لحظيًا عبر الـ MV، فهدف «≤ 15 دقيقة» يتحقق تلقائيًا بهامش كبير.

## 6. المراقبة (Prometheus)

| المقياس | المصدر |
|---|---|
| `pg_replication_slot_lag_bytes`, `pg_replication_slot_active` | استعلام مخصص في postgres_exporter: `pg_wal_lsn_diff(pg_current_wal_lsn(), confirmed_flush_lsn)` |
| `debezium_metrics_millisecondsbehindsource` | JMX exporter على Kafka Connect |
| `kafka_consumergroup_lag` | kafka-exporter |
| `altamkeen_cdc_heartbeat_age_seconds` | جامع في التطبيق يستعلم ClickHouse كل 15 ث: `now() - max(source_ts) FROM cdc_heartbeat` |
| `altamkeen_ingest_event_lag_seconds` (histogram حسب stream)، `_duplicates_total`، `_dlq_total`، `_batches_total{result}` | المُدخِل |
| `altamkeen_reconciliation_mismatch_days`، `altamkeen_fx_rates_age_hours` | مهام الدفعات |

قواعد التنبيه في `deploy/monitoring/pipeline-alerts.yml`.

**لوحة Grafana «خط الإدخال»:** (1) حداثة من طرف لطرف لكل stream (p50/p95)، (2) تأخر الـ slot بالبايت مع خط الـ 50GB، (3) MilliSecondsBehindSource، (4) تأخر المستهلكين لكل مجموعة، (5) معدل الرسائل/ث لكل موضوع، (6) المكررات المُسقطة، (7) رسائل DLQ، (8) نتيجة R1 لآخر 35 يومًا، (9) عمر أسعار الصرف.

## 7. معالجة الأعطال (Runbooks)

- **DLQ:** الـ sink يرسل الأخطاء إلى `altamkeen.dlq.cdc` مع رؤوس السياق، والمُدخِل إلى `altamkeen.dlq.events`. بعد الإصلاح: `goisan ingest:replay --topic=altamkeen.dlq.events --since=...`. آمن لأن كل شيء idempotent.
- **إعادة المعالجة من وقت محدد:** `kafka-consumer-groups --reset-offsets --to-datetime`. آمن للمسارين.
- **الـ slot في خطر (>10GB):** فحص Debezium/Connect أولًا. عند الاقتراب من 50GB نقبل الإبطال بدل امتلاء القرص.
- **فقدان الـ slot:** (1) إعادة إنشائه بتشغيل الموصل، (2) لقطة تزايدية عبر signal للجداول الحالة، (3) `analytics:backfill` لنافذة الفجوة من Postgres (المعرّفات الحتمية تمنع التكرار)، (4) تشغيل R1 على الأيام المتأثرة.
- **فرق R1:** إعادة بناء القسم كما في القسم 2: `INSERT INTO agg_x_rebuild SELECT ... FROM fact FINAL WHERE ...` ثم `REPLACE PARTITION`.
- **ClickHouse متوقف:** المستهلكون يتوقفون، Kafka يحتفظ 7 أيام، والـ slot لا يتأثر لأن Debezium يكتب في Kafka لا في CH.

## 8. الترتيب و idempotency لكل جدول

| الجدول | مفتاح Kafka | الترتيب | مفتاح idempotency |
|---|---|---|---|
| dim_* | PK | لكل صف داخل القسم | `_version` = LSN (الأكبر يفوز) |
| raw_* | PK | لكل صف | `_version` = LSN |
| fact_bond_events | bond_id | لكل سند (issued قبل paid) | `event_id` حتمي + token الكتلة + مفتاح Replacing الطبيعي |
| fact_payment_outcomes | payment_id | لكل دفعة | نفسه |
| fact_commission_events | commission_id | لكل عمولة | نفسه |
| fact_audit | id | لكل سجل | `id` |
| fx_rates | — | — | (date, currency) بإصدار = وقت التحميل |

الحقائق لا تعتمد على الترتيب بين السندات المختلفة، لأن كل حدث مستقل ومجمّع بالجمع.

## 9. PDPL: البيانات الشخصية والمحو

- لا بيانات شخصية في Kafka أو ClickHouse بتصميم الـ publication، لا بالتصفية لاحقًا.
- طلب محو متبرع: في Postgres يُجهَّل الصف ويُضبط `erased_at` (القسم 1). يصل التغيير عبر CDC فيصبح `dim_donor.is_erased = 1`. الحقائق تحمل `donor_id` رقمًا فقط، وهو اسم مستعار لا يُربط بشخص بعد التجهيل، فلا حاجة لحذفها، وتبقى المجاميع المالية صحيحة (التزام نظامي بحفظ السجلات المالية).
- **Parquet المؤرشف (payments):** لا يحوي بيانات شخصية لأن جدول payments لا يحمل أسماء أو جهات اتصال. أرشيف audit_logs (يحوي IP و changes): عند المحو تُسجَّل الحالة في `archive_catalog` كـ «يحتاج تنقية»، ومهمة `goisan archive:scrub` تعيد كتابة الملف دون صفوف/حقول الشخص، تتحقق من checksum جديد، وتستبدل الملف وتحدّث الكتالوج. موعد التنفيذ ≤ 30 يومًا من الطلب.
- Kafka: المواضيع لا تحمل بيانات شخصية، والاحتفاظ 7 أيام.

## 10. الربط بالأرشفة

1. pg_partman يحدد أقسام payments الأقدم من 60 شهرًا.
2. `goisan archive:payments --partition=...`: DETACH، تصدير Parquet (zstd) إلى التخزين، تسجيل الصف في `archive_catalog` (المسار، عدد الصفوف، المجموع، checksum).
3. التحقق: عدد الصفوف ومجموع `amount_minor` في الملف = القسم. تُقارن أيضًا مع `raw_payments` في ClickHouse للفترة نفسها.
4. DROP للقسم. الـ DETACH و DROP عمليات DDL لا تمر عبر CDC، فلا تُحذف بيانات ClickHouse (الاحتفاظ فيه 10 سنوات مستقل).

## 11. التطوير و CI

- `deploy/connect/*.json` تُسجَّل عبر REST الخاص بـ Kafka Connect، و `deploy/kafka/topics.sh` (RF=1 للتطوير)، و `deploy/clickhouse/pipeline_users.sql`.
- docker-compose الكامل في القسم 7: postgres:16 + Kafka KRaft + Connect (Debezium 2.7 + ClickHouse sink) + clickhouse:24 + redis:7 + prometheus + grafana.
- اختبار تكامل في CI: إدراج سند ودفعة في Postgres، انتظار ≤ 10 ث، التحقق من fact و agg؛ ثم إعادة تشغيل Connect وإعادة الإرسال والتأكد من عدم تضاعف المجاميع.

## 12. تغييرات يفرضها القسم 3 على القسمين 1 و 2 (للاعتماد مع تجميد v1)

1. **PG 0016 جديد:** heartbeat، signal، etl_cursors، publication بقوائم أعمدة.
2. **`outbox_events.event_id` حتمي (UUIDv5)** بدل UUIDv7. العمود يبقى `uuid`، والتغيير في كود التطبيق.
3. **حمولة الأحداث مسطحة** وفق `contracts/events/*.v1` بدل الشكل المتداخل في القسم 2.
4. **CH 0004:** `event_date` بقيمة افتراضية، ونافذة إزالة تكرار على الحقائق، و**حذف `ip` و `user_agent` و `changes` من `fact_audit`** (كانت مخالفة لـ PDPL).
5. **CH 0008 جديد:** جداول stg_* و MVs و `cdc_heartbeat`.
6. مستخدمو ClickHouse: `cdc_writer`, `events_writer`, `etl_writer`.
