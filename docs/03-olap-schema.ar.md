# القسم 2: مخزن التحليلات العمودي — ClickHouse 24

الحالة: **مسودة للمراجعة، Gate B.** الملفات: `database/migrations/clickhouse/0001–0007` (up/down) و`database/clickhouse/query_catalog.sql`. لم تُشغَّل بعد على خادم؛ أول تشغيل وقياس في Gate D.

## 1. الطبقات وتدفق البيانات

```
Postgres ── CDC (Debezium) ──► dim_*  (أبعاد، بلا بيانات شخصية)
         ── CDC ─────────────► raw_*  (نسخة حالة للسندات/الدفعات/العمولات/الاستردادات: مطابقة وتدقيق فقط)
         ── CDC audit_logs ──► fact_audit
         ── Outbox events ───► fact_bond_events / fact_payment_outcomes / fact_commission_events
                                      │ (MVs تزايدية عند كل إدراج)
                                      ▼
                                 agg_*  ◄── لوحات الجمعية والمسوق والمنصة (Q1–Q10)
                                 dict_* (أسماء الجمعيات والأوجه، أسعار الصرف)
```

## 2. القرارات الأساسية

1. **الحقائق أحداثٌ لا حالات.** السند يتغيّر حالةً (issued→paid→refunded)، والـ MV التزايدية على صف متغيّر تحسب مرتين. لذلك مصدر المقاييس أحداث الـ outbox (تُكتب في نفس معاملة Postgres)، وكل حدث يحمل بيانات السند كاملة و**توزيعه على الأوجه (allocations)**. نسخة `raw_*` عبر CDC للمطابقة فقط.
2. **مفتاح طبيعي فريد لكل حدث.** `(association_id, event_date, event_type, bond_id)`: آلة الحالات في Postgres تضمن أن السند يُصدر مرة ويُدفع مرة، فالتكرار عند إعادة التشغيل ينطوي عند الدمج.
3. **صحة الـ MV تعتمد على إدخال exactly-once** (يُفصَّل في القسم 3)، مع **مطابقة ليلية R1** داخل ClickHouse فقط (CDC مقابل الحقائق مقابل التجميعات)، وإجراء إعادة بناء لكل قسم عند أي فرق (§8).
4. **مفاتيح التقسيم من أعمدة لا تتغيّر** (`issued_at`، `created_at`، `accrued_at`)، لأن ReplacingMergeTree يدمج النسخ داخل القسم الواحد فقط. حصانة السند في القسم 1 هي ما يجعل هذا ممكناً.
5. **لا Nullable في المفاتيح والمقاييس.** القيمة 0 تعني "لا يوجد" (`cause_id`، `marketer_id`). Nullable فقط لتواريخ دورة الحياة في جداول raw.
6. **Enum8** للحالات الثابتة (نوع الحدث، الحالة، نوع الدفعة)، و**LowCardinality(String)** لما يتوسّع (القناة، المزوّد، الوسيلة، رمز الفشل، العملة).
7. **التوقيت:** التخزين UTC، والتجميع اليومي والساعي بتوقيت `Asia/Riyadh` لكل الجمعيات (السعودية واليمن +3). للتأكيد.
8. **PDPL:** لا أسماء ولا بريد ولا هواتف في ClickHouse. أسماء المتبرعين والمسوقين تُجلب في التطبيق من Postgres بالمعرّف (حتى 100 معرّف لكل طلب). عناوين الأوجه ليست بيانات شخصية فتُحفظ للعرض.
9. **المال ليس Float أبداً:** `Int64` بالوحدات الصغرى، وأسعار الصرف `Decimal(18,9)`. لهذا لا يُستخدم ترميز Gorilla (مخصص للأعداد العشرية العائمة)، ولا توجد عندنا مقاييس من هذا النوع.

## 3. تصميم الجداول

| الجدول | المحرك | ORDER BY (مفتاح الفرز) | PARTITION BY | TTL | المبرر |
|---|---|---|---|---|---|
| fact_bond_events | ReplacingMergeTree(_ingested_at) | association_id, event_date, event_type, bond_id | شهر | 10 سنوات | كل الاستعلامات تبدأ بالجمعية ثم مدى تاريخ ثم نوع الحدث |
| fact_payment_outcomes | ReplacingMergeTree | association_id, event_date, kind, payment_id | شهر | 10 سنوات | النتائج النهائية فقط (نجح/فشل/أُلغي) |
| fact_commission_events | ReplacingMergeTree | association_id, event_date, event_type, commission_id | شهر | 10 سنوات | |
| fact_audit | ReplacingMergeTree(_version) | effective_association_id, created_date, action, id | شهر | 10 سنوات | الجمعية الفعلية تشمل وصول المشغّل نيابة عنها |
| raw_donation_bonds / raw_payments / raw_commission_entries | ReplacingMergeTree(_version, _is_deleted) | association_id, id | شهر على عمود ثابت | 10 سنوات | نسخة حالة؛ تُقرأ بـ FINAL في المطابقة فقط |
| dim_* | ReplacingMergeTree(_version, _is_deleted) | المفتاح الأساسي | — | — | صغيرة؛ مصدر القواميس |
| agg_donations_daily | AggregatingMergeTree | association_id, day, currency, channel | سنة | 10 سنوات | Q1، Q4، Q8 |
| agg_cause_daily | AggregatingMergeTree | association_id, cause_id, day, currency | سنة | 10 سنوات | Q2 وشريط التقدّم |
| agg_bond_funnel_daily | AggregatingMergeTree | association_id, issued_day, channel | سنة | 10 سنوات | Q3 حسب يوم الإصدار |
| agg_payment_outcomes_hourly | AggregatingMergeTree | association_id, hour, kind, method, provider, status, failure_code, currency | شهر | 25 شهراً | Q5 تشغيلي |
| agg_payment_outcomes_daily | AggregatingMergeTree | association_id, day, … | سنة | 10 سنوات | Q5 طويل المدى، Q6 |
| agg_donor_activity | AggregatingMergeTree | association_id, donor_id | — | — | Q7 (أفواج، bitmap للأشهر النشطة) |
| agg_marketer_daily | AggregatingMergeTree | association_id, marketer_id, day, currency | سنة | 10 سنوات | Q9؛ فهرس bloom على marketer_id لبوابة المسوق |
| agg_audit_hourly | AggregatingMergeTree | effective_association_id, hour, action, actor_scope | شهر | 10 سنوات | Q10 |

فهارس التخطي: `bloom_filter` على `donor_id` (تتبّع متبرع)، و`minmax` على `amount_minor` (مراقبة التبرعات الكبيرة، Q11).

## 4. جدول الضغط

| دلالة العمود | الأمثلة | الترميز | السبب |
|---|---|---|---|
| معرّف متزايد داخل مفتاح الفرز | bond_id، payment_id، id | `Delta, ZSTD(1)` | فروق صغيرة متتالية |
| معرّف عشوائي | donor_id، cause_id، marketer_id | `ZSTD(1)` | لا نمط تسلسلي |
| طابع زمني شبه مرتب | event_at، issued_at | `Delta, ZSTD(1)` | مرتّب جزئياً ضمن المفتاح |
| طابع زمني مرتب تماماً | created_at في raw | `DoubleDelta, ZSTD(1)` | فروق شبه ثابتة |
| تاريخ في المفتاح | event_date، day | `Delta, ZSTD(1)` | تكرار طويل |
| مبالغ وأعداد صحيحة | amount_minor، rate_bps | `T64, ZSTD(1)` | T64 يقص البتات غير المستخدمة |
| نص منخفض التنوع | currency، channel، method | LowCardinality (قاموس) + LZ4 الافتراضي | |
| نص طويل/JSON | title_ar، title_en (ip و user_agent و changes حُذفت من fact_audit في القسم 3) | `ZSTD(3)` | نسبة ضغط أعلى لقراءات نادرة |
| حالات التجميع | uniq، tdigest، bitmap | الافتراضي (LZ4) | تُقرأ كثيراً، فك الضغط أسرع |
| أعداد عائمة | — | Gorilla غير مستخدم | لا مقاييس Float في النطاق |

التقدير الأولي: 6 إلى 10 أضعاف ضغط على `fact_bond_events` (حوالي 15 إلى 25 بايت للصف مقابل حوالي 150 بايت منطقياً). يُقاس فعلياً في Gate D.

## 5. العروض المادية (MVs)

كلها **تزايدية عند الإدراج** (تحديثها = تأخر الإدخال، الهدف 5 ثوانٍ أو أقل). لا يوجد تحديث عند الاستعلام.

| MV | المصدر | ما تجمّعه | يخدم |
|---|---|---|---|
| mv_donations_daily | fact_bond_events | عدد ومبلغ الإصدار/الدفع/الإلغاء، متبرعون مميّزون، مئينات المبلغ | Q1، Q4، Q8 |
| mv_cause_daily | fact_bond_events (ARRAY JOIN allocations) | المدفوع والمسترد لكل وجه | Q2 |
| mv_bond_funnel_daily | fact_bond_events | قمع حسب يوم الإصدار، زمن السداد p50/p90 | Q3 |
| mv_payment_outcomes_hourly / _daily | fact_payment_outcomes | المحاولات والمبالغ حسب الوسيلة والمزوّد والحالة ورمز الفشل | Q5، Q6 |
| mv_donor_activity | fact_bond_events (paid) | أول وآخر تبرع، bitmap الأشهر النشطة | Q7 |
| mv_marketer_bonds_daily + mv_marketer_commissions_daily | الحدثان | المدفوع عبر المسوق + المستحق/المسوّى/الملغى | Q9 |
| mv_audit_hourly | fact_audit | الأحداث، أفعال المشغّل، الفاعلون المميّزون | Q10 |

## 6. كتالوج الاستعلامات (النص الكامل في query_catalog.sql)

الأحجام على أساس 50 مليون سند سنوياً لنحو 1,000 جمعية (حوالي 100 مليون حدث سند في السنة).

| # | الاستعلام | المصدر | الصفوف الممسوحة (سنة) | هدف p95 |
|---|---|---|---|---|
| Q1 | التبرعات زمنياً (جمعية) | agg_donations_daily | ~1–3 آلاف | 50 ms |
| Q1-P | إجمالي المنصة بالريال (FX) | agg_donations_daily | ~1–3 مليون | 150 ms |
| Q2 / Q2-B | أعلى الأوجه / شريط التقدّم | agg_cause_daily | ~10 آلاف / ≤365 | 50 / 20 ms |
| Q3 | قمع السند وزمن السداد | agg_bond_funnel_daily | ~1.5 ألف | 50 ms |
| Q4 | متوسط التبرع والمئينات | agg_donations_daily | ~1–3 آلاف | 50 ms |
| Q5 / Q5-F | نجاح التحصيل 24 ساعة / رموز الفشل | hourly / daily | ~100 / ~5 آلاف | 50 ms |
| Q6 | معدل الاسترداد | agg_payment_outcomes_daily | ~5 آلاف | 50 ms |
| Q7 | أفواج المتبرعين | agg_donor_activity | 5 آلاف (متوسط) إلى 500 ألف (أكبر جمعية) | 300 ms |
| Q8 / Q8-X | المتبرعون النشطون تقريبي / دقيق للتقارير النظامية | agg / fact | ~1–3 آلاف / ~100 ألف | 50 / 500 ms |
| Q9 / Q9-M | أداء المسوقين / بوابة المسوق | agg_marketer_daily | ~1.5 ألف / ~1.5 مليون (فهرس bloom) | 50 / 150 ms |
| Q10 / Q10-O | خريطة النشاط / وصول المشغّل | agg_audit_hourly | ~7 آلاف شهرياً / عبر المنصة | 100 / 300 ms |
| Q11 | تبرعات كبيرة (AML) آخر 30 يوماً | fact_bond_events + minmax | ~9 ملايين قبل التخطي | 500 ms |
| R1 | المطابقة الليلية | raw FINAL + fact FINAL + agg | شهر كامل | دُفعي، 5 s أو أقل |

`uniqCombined64` تقريبي (خطأ حوالي 0.5%) ومناسب للوحات؛ التقارير النظامية تستخدم `uniqExact` على الحقائق (Q8-X).

## 7. عقد حمولة الـ Outbox (يعتمد عليه القسم 3)

- `bond.issued | bond.paid | bond.cancelled | bond.refunded`: `event_id`، `occurred_at`، `association_id`، و`bond{id, donor_id, cause_id, marketer_id, channel, currency, amount_minor, issued_at}`، و`allocations[{cause_id, amount_minor}]`. **التوزيع إلزامي وغير فارغ**: سطر واحد للسند أحادي الوجه، و`cause_id=0` للتبرع العام.
- `payment.succeeded | payment.failed | payment.voided`: `payment{id, bond_id, kind, method, provider, status, failure_code, currency, amount_minor}`.
- `commission.accrued | commission.settled | commission.cancelled`: `commission{id, marketer_id, bond_id, plan_id, rate_bps, base_amount_minor, amount_minor, currency}`.

متطلب على التطبيق (القسم 5): كتابة الحدث في نفس معاملة تغيير الحالة.

## 8. سلامة تغيير المخطط وإعادة البناء

- إضافة عمود بقيمة افتراضية: آمنة (تغيير في البيانات الوصفية فقط).
- تغيير ORDER BY: غير ممكن في مكانه. يُنشأ جدول جديد، ثم `INSERT … SELECT` قسماً قسماً، ثم `EXCHANGE TABLES`.
- تغيير استعلام MV: MV جديدة إلى جدول تجميع جديد، ثم ملء الأقسام القديمة من الحقائق بـ FINAL، ثم التبديل.
- **إعادة بناء قسم عند فرق R1:** `INSERT INTO agg_x_rebuild SELECT <استعلام الـ MV> FROM fact FINAL WHERE السنة = P`، ثم `ALTER TABLE agg_x REPLACE PARTITION P FROM agg_x_rebuild`.
- تغيير الترميز: `ALTER … MODIFY COLUMN … CODEC` يطبق على الأجزاء الجديدة، ثم `OPTIMIZE … PARTITION … FINAL` لإعادة الضغط.

## 9. بديل Snowflake (خلف نفس واجهة AnalyticsRepository)

- **المستودعات الافتراضية:** `WH_DASH` بحجم XSMALL، إيقاف تلقائي بعد 60 ثانية، متعدد العناقيد من 1 إلى 3، مهلة الاستعلام 30 ثانية. `WH_BATCH` بحجم MEDIUM للمطابقة والملء الخلفي. الإدخال عبر Snowpipe Streaming (Kafka connector) بدون مستودع دائم.
- **التجميعات:** Dynamic Tables بـ `TARGET_LAG = '1 minute'` بدل الـ MVs، و`HLL_ACCUMULATE` و`APPROX_PERCENTILE_ACCUMULATE` كحالات قابلة للدمج.
- **التقليم:** `CLUSTER BY (association_id, event_date)` على الحقائق، والفلاتر دائماً على الجمعية والتاريخ لتقليم micro-partitions.
- **حواجز الكلفة:** Resource Monitor بحصة شهرية، تنبيه عند 75% وإيقاف `WH_DASH` عند 100%. الاستفادة من result cache لمدة 24 ساعة. ممنوع `SELECT *` على الحقائق من اللوحات.
- **المقايضة:** التحديث حوالي دقيقة مقابل حوالي 5 ثوانٍ، وكلفة رصيد لكل تحديث، ولا محاكي محلي لـ CI. لذلك يبقى ClickHouse هو الأساس.

## 10. نقاط للتأكيد في Gate B

1. توقيت التجميع الموحّد `Asia/Riyadh` لكل الجمعيات.
2. بداية الأسبوع السبت في Q3 (`toStartOfWeek(…, 6)`).
3. الاسترداد الجزئي لا ينقص تقدّم الوجه (فقط الاسترداد الكامل `bond.refunded`)، ويظهر في Q6.
4. الاحتفاظ 10 سنوات في ClickHouse لكل الحقائق، و25 شهراً للتجميع الساعي للدفعات.
