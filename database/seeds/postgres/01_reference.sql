-- Reference data: 50 associations, users, causes, marketers, plans, donors (+ contacts).
-- Ids are explicit and contiguous so every derived id is computable.
\set ON_ERROR_STOP on
BEGIN;
-- associations: every 10th is a Yemeni association (YER)
INSERT INTO associations (id, public_id, code, slug, name_ar, name_en, license_number, default_currency, status, created_at)
OVERRIDING SYSTEM VALUE
SELECT a, md5('assoc' || a)::uuid, 'AS' || lpad(a::text, 3, '0'), 'assoc-' || a,
       'جمعية خيرية ' || a, 'Charity ' || a, 'NCNP-' || (100000 + a),
       CASE WHEN a % 10 = 0 THEN 'YER' ELSE 'SAR' END, 'active', c.start_at - interval '30 days'
FROM seed.config c, generate_series(1, c.associations) a;

-- users: 2 per association (owner, admin) + 3 platform staff
INSERT INTO users (id, public_id, scope, association_id, email, name, password_hash, role, created_at)
OVERRIDING SYSTEM VALUE
SELECT (a - 1) * 2 + r, md5('user' || ((a - 1) * 2 + r))::uuid, 'association', a,
       'u' || r || '@assoc' || a || '.example', 'مستخدم ' || ((a - 1) * 2 + r),
       '$argon2id$v=19$m=65536,t=3,p=4$YmVuY2g$YmVuY2hoYXNo', CASE r WHEN 1 THEN 'assoc_owner' ELSE 'assoc_admin' END,
       c.start_at - interval '30 days'
FROM seed.config c, generate_series(1, c.associations) a, generate_series(1, 2) r;
INSERT INTO users (id, public_id, scope, association_id, email, name, password_hash, role, created_at)
OVERRIDING SYSTEM VALUE
SELECT c.associations * 2 + p, md5('puser' || p)::uuid, 'platform', NULL, 'ops' || p || '@tamkeen.example',
       'مشغل ' || p, '$argon2id$v=19$m=65536,t=3,p=4$YmVuY2g$YmVuY2hoYXNo',
       (ARRAY['super_admin','platform_admin','platform_staff'])[p], c.start_at - interval '30 days'
FROM seed.config c, generate_series(1, 3) p;

-- causes: 20 per association; id = (a-1)*20 + k
INSERT INTO donation_causes (id, public_id, association_id, title_ar, title_en, category, target_amount_minor,
                             currency, status, starts_at, created_at)
OVERRIDING SYSTEM VALUE
SELECT (a - 1) * c.causes_per_assoc + k, md5('cause' || ((a - 1) * c.causes_per_assoc + k))::uuid, a,
       seed.pick(ARRAY['سقيا ماء','كفالة يتيم','سلة غذائية','علاج مريض','بناء مسجد','حقيبة مدرسية','إفطار صائم','كسوة شتاء'], k)
         || ' ' || k,
       'Cause ' || k,
       seed.pick(ARRAY['water','orphans','food','health','mosques','education','ramadan','winter'], k),
       CASE WHEN k % 4 = 0 THEN NULL ELSE (50000 + k * 25000)::bigint * 100 END,
       CASE WHEN a % 10 = 0 THEN 'YER' ELSE 'SAR' END, 'active', c.start_at, c.start_at - interval '7 days'
FROM seed.config c, generate_series(1, c.associations) a, generate_series(1, c.causes_per_assoc) k;

-- commission plans: one per association, id = a (250 bps; every 5th association 300 bps)
INSERT INTO commission_plans (id, association_id, name, rate_bps, effective_from, status)
OVERRIDING SYSTEM VALUE
SELECT a, a, 'standard', CASE WHEN a % 5 = 0 THEN 300 ELSE 250 END, c.start_at - interval '30 days', 'active'
FROM seed.config c, generate_series(1, c.associations) a;

-- marketers: platform-level (association_id NULL), 4 linked to each association; id = (a-1)*4 + k
INSERT INTO marketers (id, public_id, association_id, full_name, phone, status, created_at)
OVERRIDING SYSTEM VALUE
SELECT (a - 1) * c.marketers_per_assoc + k, md5('mkt' || ((a - 1) * c.marketers_per_assoc + k))::uuid, NULL,
       'مسوق ' || ((a - 1) * c.marketers_per_assoc + k),
       '+9665' || lpad(((a - 1) * c.marketers_per_assoc + k)::text, 8, '0'), 'active', c.start_at - interval '30 days'
FROM seed.config c, generate_series(1, c.associations) a, generate_series(1, c.marketers_per_assoc) k;
INSERT INTO marketer_associations (marketer_id, association_id, commission_plan_id, active_from)
SELECT (a - 1) * c.marketers_per_assoc + k, a, a, c.start_at - interval '30 days'
FROM seed.config c, generate_series(1, c.associations) a, generate_series(1, c.marketers_per_assoc) k;

-- donors: contiguous block per association; id = (a-1)*D + j
INSERT INTO donors (id, public_id, association_id, donor_type, display_name, organization_cr, country, city,
                    is_anonymous, kyc_level, kyc_verified_at, acquisition_channel, created_at)
OVERRIDING SYSTEM VALUE
SELECT d.id, md5('donor' || d.id)::uuid, d.a,
       CASE WHEN d.r < 5 THEN 'organization' ELSE 'individual' END,
       CASE WHEN d.r BETWEEN 5 AND 14 THEN NULL ELSE 'متبرع ' || d.id END,
       CASE WHEN d.r < 5 THEN '10' || lpad(d.id::text, 8, '0') END,
       CASE WHEN d.a % 10 = 0 THEN 'YE' ELSE 'SA' END,
       CASE WHEN d.a % 10 = 0 THEN seed.pick(ARRAY['عدن','المكلا','سيئون','تعز'], d.id)
            ELSE seed.pick(ARRAY['الرياض','جدة','مكة المكرمة','المدينة المنورة','الدمام','أبها'], d.id) END,
       d.r BETWEEN 5 AND 14,
       CASE WHEN d.r BETWEEN 15 AND 24 THEN 'basic' ELSE 'none' END,
       CASE WHEN d.r BETWEEN 15 AND 24 THEN d.created_at END,
       seed.pick(ARRAY['direct','web','marketer','campaign','sms'], d.id / 7),
       d.created_at
FROM (
  SELECT (a - 1)::bigint * c.donors_per_assoc + j AS id, a,
         seed.h((a - 1)::bigint * c.donors_per_assoc + j, 48271) % 100 AS r,
         c.start_at - interval '30 days' + (j % 1000) * interval '1 hour' AS created_at
  FROM seed.config c, generate_series(1, c.associations) a, generate_series(1, c.donors_per_assoc) j
) d;

-- one primary phone for every second donor
INSERT INTO donor_contacts (public_id, association_id, donor_id, contact_type, value, value_normalized,
                            is_primary, consent_marketing, consent_verified_at, created_at)
SELECT md5('contact' || d.id)::uuid, d.association_id, d.id, 'phone',
       '05' || lpad(d.id::text, 8, '0'), '+9665' || lpad(d.id::text, 8, '0'),
       true, d.id % 3 = 0, CASE WHEN d.id % 3 = 0 THEN d.created_at END, d.created_at
FROM donors d WHERE d.id % 2 = 0;
COMMIT;
ANALYZE associations, users, donation_causes, commission_plans, marketers, marketer_associations, donors, donor_contacts;
