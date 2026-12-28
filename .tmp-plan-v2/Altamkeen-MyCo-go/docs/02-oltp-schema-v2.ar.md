# القسم 1 (الإصدار 2): نموذج OLTP لبوابة بيت التمكين التجارية — PostgreSQL 16

الحالة: **مُعاد للمراجعة بعد اعتماد Gate A مع التعديلات.** لا يوجد كود Go بعد. ملفات DDL الكاملة في `database/migrations/postgres` (15 ترحيلاً، لكل منها `up`/`down`).

## 1. ما تغيّر عن الإصدار 1

| البند | التنفيذ |
|---|---|
| المجال | `tenants→associations`، `customers→donors`، `products→donation_causes`، `orders→donation_bonds`، `order_items→bond_items` |
| عمود المستأجر | `association_id` موحّد في كل الجداول (بدل `tenant_id`) |
| المشغّل | `users.scope = platform/association`؛ مستخدمو المنصة `association_id = NULL` |
| الكيانات الجديدة 7.1–7.8 | كلها مضافة: marketers، marketer_associations، commission_plans، commission_entries، donor_contacts، data_processing_consents، archive_catalog، refunds |
| الاحتفاظ | payments: 60 شهراً حاراً، ثم DETACH → Parquet → تحقق → DROP |
| العملات | جدول `currencies` + FK من كل عمود `currency` |
| RLS | مفعّل على 18 جدولاً (التفاصيل §4) |
| حصانة السند | trigger يمنع تعديل الحقول المالية ويفرض انتقالات الحالة ويمنع الحذف |

## 2. تعديلات أقترحها على مذكرة الاعتماد (للتأكيد)

1. **فحص `decimal_places` عبر CHECK:** لا يلزم. المبالغ مخزنة كوحدات صغرى صحيحة، فلا يوجد ما يُفحص على مستوى الصف؛ و`CHECK` لا يقبل subquery أصلاً. الـ FK إلى `currencies` يضمن صحة العملة، و`decimal_places` يُستخدم عند العرض والتصدير وتحويل FX في ClickHouse.
2. **`refunds` مع `payments.kind='refund'`:** المذكرة تذكر الاثنين. الحل: `refunds` = ملف طلب الاسترداد (السبب، الموافقة، مبدأ "أربع أعين": المعتمد ≠ مقدم الطلب)، و`payments` (kind=refund) = حركة المال الفعلية، ويربطهما `refund_payment_id`.
3. **مصدر نسبة العمولة:** `marketer_associations` يشير إلى `commission_plan_id`، و`commission_rate_bps` فيه يصبح **تجاوزاً اختيارياً**. النسبة الفعلية تُنسخ إلى `commission_entries.rate_bps` لحظة الاستحقاق. التقريب: floor لصالح الجمعية.
4. **تفرّد جهات الاتصال:** على `value_normalized` (بريد بأحرف صغيرة، هاتف E.164) لا على `value` الخام، وإلا مرّ نفس الرقم بصيغتين.
5. **أرشفة السندات بعد 60 شهراً:** `donation_bonds` غير مقسّم (قرار 5)، فلا يمكن فصل أقسامه بعد 60 شهراً. في v1 يبقى في PG (≈15 GB/سنة، مقبول). قرار الأرشفة يُتخذ مع قرار التقسيم في Gate D.
6. **دخول المشغّل:** عبر دور قاعدة بيانات منفصل `app_platform` بـ pool منفصل، لا عبر إعداد جلسة. هكذا تبقى سياسة `app_rw` مساواة بسيطة تستخدم الفهارس، وكل وصول للمشغّل مسجّل في `audit_logs.on_behalf_of_association_id`.
7. **ترقيم السند:** بدون فجوات عبر `bond_number_sequences` داخل نفس المعاملة (التراجع يُرجع الرقم). الصيغة `BND-{code}-{10 أرقام}`.
8. **`refunded_at`:** أُضيف إلى السند ليكتمل فحص الحالة.

## 3. ERD

```mermaid
erDiagram
  ASSOCIATIONS ||--o{ USERS : "staff (scope=association)"
  ASSOCIATIONS ||--o{ DONORS : has
  DONORS ||--o{ DONOR_CONTACTS : has
  DONORS ||--o{ DATA_PROCESSING_CONSENTS : grants
  ASSOCIATIONS ||--o{ DONATION_CAUSES : runs
  ASSOCIATIONS ||--o{ COMMISSION_PLANS : defines
  MARKETERS ||--o{ MARKETER_ASSOCIATIONS : "linked to"
  ASSOCIATIONS ||--o{ MARKETER_ASSOCIATIONS : "works with"
  COMMISSION_PLANS |o--o{ MARKETER_ASSOCIATIONS : "rate source"
  DONORS ||--o{ DONATION_BONDS : donates
  DONATION_CAUSES |o--o{ DONATION_BONDS : "single-cause bond"
  MARKETERS |o--o{ DONATION_BONDS : "attributed to"
  DONATION_BONDS ||--o{ BOND_ITEMS : "optional lines"
  DONATION_CAUSES ||--o{ BOND_ITEMS : funds
  DONATION_BONDS ||--o{ PAYMENTS : "settled by"
  PAYMENTS |o--o{ PAYMENTS : "refund of"
  DONATION_BONDS ||--o{ REFUNDS : "refund cases"
  DONATION_BONDS ||--o{ COMMISSION_ENTRIES : accrues
  MARKETERS ||--o{ COMMISSION_ENTRIES : earns
  USERS ||--o{ PERSONAL_ACCESS_TOKENS : owns
  ASSOCIATIONS ||--o{ AUDIT_LOGS : "audited"
  ASSOCIATIONS ||--o{ OUTBOX_EVENTS : emits
```

## 4. RLS والصلاحيات

| الجدول | app_rw (الجمعية) | app_platform (المشغّل) |
|---|---|---|
| associations | صفها فقط، قراءة/تعديل | الكل |
| users, donors, donor_contacts, causes, plans, bonds, payments, refunds, commissions, marketer_associations | `association_id = app.association_id`، بلا DELETE | الكل |
| marketers | مسوقوها + مسوقو المنصة المرتبطون بها | الكل |
| bond_items, audit_logs | SELECT, INSERT فقط | SELECT, INSERT |
| data_processing_consents | INSERT + تعديل `revoked_at` فقط | نفسه |
| outbox_events | INSERT فقط (يُقرأ عبر WAL) | INSERT |
| archive_catalog | لا وصول | قراءة/كتابة |
| donor_contacts DELETE | لا | نعم (مهمة حذف PDPL فقط) |

- السياق: كل معاملة تبدأ بـ `set_config('app.association_id', $1, true)`. بدونه: صفر صفوف (fail closed).
- تسجيل الدخول قبل وجود سياق يمر عبر دالة `auth_find_user` (SECURITY DEFINER).
- الأقسام (partitions) لا ترث أي صلاحية؛ الوصول فقط عبر الجدول الأب حيث تنطبق RLS.
- `debezium_repl` بـ BYPASSRLS لقراءة اللقطة الأولى.

## 5. الاحتفاظ

| الجدول | PG حار | بعده | ClickHouse | أرشيف |
|---|---|---|---|---|
| payments | 60 شهراً، أقسام شهرية | DETACH → Parquet → تحقق → DROP | 10 سنوات (TTL) | Parquet WORM 10+ |
| donation_bonds, bond_items, refunds, commission_entries | غير مقسّمة، تبقى (قرار Gate D) | — | 10 سنوات | عند التقسيم |
| audit_logs | 24 شهراً، شهرية (بانتظار الرأي القانوني) | DETACH → Parquet → DROP | 10 سنوات | Parquet WORM |
| outbox_events | 7 أيام، يومية | DROP | يُستهلك كأحداث | — |

## 6. كتالوج الفهارس (مختصر)

| الفهرس | يخدم |
|---|---|
| `bonds_list_idx` | قائمة السندات keyset `(issued_at, id)` |
| `bonds_donor_idx` | سجل تبرعات المتبرع |
| `bonds_cause_idx` (جزئي) | آخر التبرعات لوجه معيّن (قائمة محدودة) |
| `bonds_marketer_idx` | استحقاق العمولات لسندات المسوق |
| `bonds_unpaid_idx` (جزئي) | مهمة متابعة السندات غير المدفوعة |
| `payments_bond_idx` / `payments_provider_idx` / `payments_recon_idx` | تفاصيل السند / webhooks / التسوية |
| `payments_public_idx` + UUIDv7 | جلب دفعة بالمعرّف العام مع تقليم لقسم واحد |
| `donor_contacts_value_uq` | منع تكرار جهة الاتصال داخل الجمعية |
| `consents_active_uq` | موافقة فعّالة واحدة لكل غرض |
| `ce_marketer_status_idx` | دفعة تسوية العمولات (التقارير من ClickHouse) |
| `refunds_queue_idx` | طابور اعتماد الاستردادات |
| `audit_operator_idx` | تقرير وصول المشغّل إلى الجمعيات |

## 7. الاستعلامات الممنوعة على Postgres (الحدّ، محدّث للمجال)

1. Q1 التبرعات زمنياً × الجمعية × العملة × القناة.
2. Q2 تقدّم الأوجه (المحصّل مقابل الهدف) وأعلى الأوجه، **بما فيه شريط التقدّم في صفحة الوجه**.
3. Q3 قمع السند issued → paid وزمن السداد.
4. Q4 متوسط التبرع والمئينات.
5. Q5 نجاح التحصيل حسب الوسيلة × المزوّد × الساعة.
6. Q6 معدل الاسترداد.
7. Q7 أفواج المتبرعين والاحتفاظ بهم (المتبرع المتكرر).
8. Q8 المتبرعون النشطون (uniq).
9. Q9 أداء المسوقين والعمولات (مستحق مقابل مسوّى).
10. Q10 نشاط التدقيق ووصول المشغّل عبر الجمعيات.

## 8. بنود مفتوحة (لا تمنع Gate B)

- حالة `partially_refunded` للسند: غير موجودة حالياً حسب قائمتكم؛ الاسترداد الجزئي يبقى السند `paid` ويُرصد في `refunds`.
- أعمدة ZATCA على السند (UUID، QR، hash): Gate B/C.
- مدد الاحتفاظ النهائية لكل نوع سجل: بانتظار المستشار القانوني.
- هل يُسمح لمسوق تابع لجمعية بالارتباط بجمعية أخرى؟ حالياً لا قيد في القاعدة؛ القاعدة في طبقة الخدمة.

## 9. التطبيق

1. `database/bootstrap/00_roles.sql` بصلاحية superuser (الأدوار، قاعدة البيانات، pg_partman).
2. `scripts/migrate-pg.ps1 -Url postgres://app_migrator:...@localhost:5432/altamkeen`.
3. لم تُشغَّل هذه الملفات بعد على خادم فعلي؛ أول تشغيل آلي مع اختبارات up/down في Docker ضمن Gate D.
