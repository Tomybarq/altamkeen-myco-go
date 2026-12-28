DELETE FROM partman.part_config WHERE parent_table = 'public.payments';
DROP TABLE IF EXISTS payments CASCADE;
DROP TABLE IF EXISTS partman.template_public_payments;
