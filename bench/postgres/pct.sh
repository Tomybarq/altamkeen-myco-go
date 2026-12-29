#!/usr/bin/env bash
# p50 p95 p99 (ms) and count from pgbench per-transaction logs: pct.sh <log prefix>
cat /results/"$1".* | awk '{print $3}' | sort -n | \
  awk '{a[NR]=$1} END {if (NR==0) {print "NaN NaN NaN 0"; exit}; printf "%.2f %.2f %.2f %d\n", a[int(NR*0.5)+1]/1000, a[int(NR*0.95)]/1000, a[int(NR*0.99)]/1000, NR}'
