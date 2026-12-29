-- 0002: currency reference table (Gate A decision 4)
CREATE TABLE currencies (
  code            char(3)  PRIMARY KEY CHECK (code ~ '^[A-Z]{3}$'),
  decimal_places  smallint NOT NULL CHECK (decimal_places BETWEEN 0 AND 4),
  name_ar         text     NOT NULL,
  name_en         text     NOT NULL,
  is_active       boolean  NOT NULL DEFAULT true
);

INSERT INTO currencies (code, decimal_places, name_ar, name_en) VALUES
  ('SAR', 2, 'ريال سعودي',   'Saudi Riyal'),
  ('YER', 2, 'ريال يمني',    'Yemeni Rial'),
  ('USD', 2, 'دولار أمريكي', 'US Dollar'),
  ('AED', 2, 'درهم إماراتي', 'UAE Dirham'),
  ('KWD', 3, 'دينار كويتي',  'Kuwaiti Dinar'),
  ('EUR', 2, 'يورو',         'Euro');
