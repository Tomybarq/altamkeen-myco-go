-- Pipeline writers (run once by the CH admin; passwords come from the secret store).
CREATE USER IF NOT EXISTS cdc_writer IDENTIFIED WITH sha256_password BY '{{CH_CDC_PASSWORD}}';
GRANT INSERT, SELECT ON altamkeen.stg_* TO cdc_writer;
-- MVs write to dim_* / raw_* / cdc_heartbeat with the definer's rights at insert time:
GRANT INSERT ON altamkeen.dim_* TO cdc_writer;
GRANT INSERT ON altamkeen.raw_* TO cdc_writer;
GRANT INSERT ON altamkeen.cdc_heartbeat TO cdc_writer;

CREATE USER IF NOT EXISTS events_writer IDENTIFIED WITH sha256_password BY '{{CH_EVENTS_PASSWORD}}';
GRANT INSERT ON altamkeen.fact_* TO events_writer;
GRANT INSERT ON altamkeen.agg_* TO events_writer;   -- MVs fire under the inserting user
GRANT SELECT ON altamkeen.fact_* TO events_writer;  -- partition rebuild verification

CREATE USER IF NOT EXISTS etl_writer IDENTIFIED WITH sha256_password BY '{{CH_ETL_PASSWORD}}';
GRANT INSERT, SELECT ON altamkeen.fx_rates TO etl_writer;
GRANT SYSTEM RELOAD DICTIONARY ON altamkeen.dict_fx TO etl_writer;
