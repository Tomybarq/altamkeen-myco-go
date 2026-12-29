#!/usr/bin/env bash
# Creates all pipeline topics. Dev: RF=1. Prod: RF=3, min.insync.replicas=2.
set -euo pipefail
BS="${BOOTSTRAP:-localhost:9092}"
RF="${RF:-1}"
mk() { kafka-topics.sh --bootstrap-server "$BS" --create --if-not-exists --topic "$1" \
        --partitions "$2" --replication-factor "$RF" --config "$3" ${4:+--config "$4"} \
        --config compression.type=zstd; }

DAY=86400000
# CDC: slowly changing dimensions (compacted: latest state per key kept for rebuilds)
for t in associations donation_causes marketers donors; do
  mk "altamkeen.cdc.public.$t" 3 cleanup.policy=compact "min.compaction.lag.ms=$DAY"
done
# CDC: financial state (7 days)
for t in donation_bonds payments commission_entries refunds; do
  mk "altamkeen.cdc.public.$t" 12 cleanup.policy=delete "retention.ms=$((7*DAY))"
done
mk altamkeen.cdc.public.audit_logs 6 cleanup.policy=delete "retention.ms=$((7*DAY))"
mk altamkeen.cdc.public.debezium_heartbeat 1 cleanup.policy=delete "retention.ms=$DAY"
mk altamkeen.cdc.public.debezium_signal 1 cleanup.policy=delete "retention.ms=$DAY"
# Outbox business events (key = aggregate id => per-aggregate ordering)
for t in bond payment commission; do
  mk "altamkeen.events.$t" 12 cleanup.policy=delete "retention.ms=$((7*DAY))"
done
# Dead letters (30 days)
mk altamkeen.dlq.cdc 3 cleanup.policy=delete "retention.ms=$((30*DAY))"
mk altamkeen.dlq.events 3 cleanup.policy=delete "retention.ms=$((30*DAY))"
