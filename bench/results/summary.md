# Gate D results

Scale: 0.01 (100000 bonds). Clients (pgbench): 16. Duration: 60s.

| store | query | conc | target p95 ms | p50 | p95 | p99 | n | pass |
|---|---|---|---|---|---|---|---|---|
| postgres | read_bond_lookup | 16 | 5 | 1.26 | 4.35 | 11.92 | 506425 | True |
| postgres | read_donor_history | 16 | 10 | 1.33 | 3.93 | 9.13 | 526878 | True |
| postgres | read_bond_list_page | 16 | 10 | 2.02 | 8.79 | 19.05 | 303882 | True |
| postgres | write_issue_and_pay | 16 | 30 | 15.29 | 40.02 | 67.01 | 50790 | False |
| clickhouse | Q1-P | 1 | 150 | 17 | 39 | 52 | 300 | True |
| clickhouse | Q1-P | 8 | 150 | 41 | 93 | 116 | 300 | True |
| clickhouse | Q1 | 1 | 50 | 10 | 15 | 37 | 300 | True |
| clickhouse | Q1 | 8 | 50 | 25 | 44 | 61 | 300 | True |
| clickhouse | Q10-O | 1 | 150 | 16 | 21 | 34 | 300 | True |
| clickhouse | Q10-O | 8 | 150 | 45 | 99 | 136 | 300 | True |
| clickhouse | Q10 | 1 | 50 | 17 | 30 | 51 | 300 | True |
| clickhouse | Q10 | 8 | 50 | 82 | 169 | 205 | 300 | False |
| clickhouse | Q11 | 1 | 150 | 13 | 33 | 48 | 300 | True |
| clickhouse | Q11 | 8 | 150 | 24 | 40 | 47 | 300 | True |
| clickhouse | Q2-B | 1 | 50 | 10 | 17 | 25 | 300 | True |
| clickhouse | Q2-B | 8 | 50 | 24 | 37 | 46 | 300 | True |
| clickhouse | Q2 | 1 | 50 | 13 | 37 | 53 | 300 | True |
| clickhouse | Q2 | 8 | 50 | 28 | 51 | 74 | 300 | False |
| clickhouse | Q3 | 1 | 50 | 16 | 29 | 37 | 300 | True |
| clickhouse | Q3 | 8 | 50 | 33 | 121 | 161 | 300 | False |
| clickhouse | Q4 | 1 | 50 | 15 | 33 | 53 | 300 | True |
| clickhouse | Q4 | 8 | 50 | 24 | 33 | 39 | 300 | True |
| clickhouse | Q5-F | 1 | 50 | 11 | 19 | 23 | 300 | True |
| clickhouse | Q5-F | 8 | 50 | 22 | 37 | 50 | 300 | True |
| clickhouse | Q5 | 1 | 50 | 13 | 34 | 48 | 300 | True |
| clickhouse | Q5 | 8 | 50 | 38 | 81 | 109 | 300 | False |
| clickhouse | Q6 | 1 | 50 | 13 | 22 | 37 | 300 | True |
| clickhouse | Q6 | 8 | 50 | 33 | 52 | 67 | 300 | False |
| clickhouse | Q7 | 1 | 50 | 16 | 25 | 29 | 300 | True |
| clickhouse | Q7 | 8 | 50 | 63 | 147 | 183 | 300 | False |
| clickhouse | Q8-X | 1 | 500 | 19 | 36 | 45 | 300 | True |
| clickhouse | Q8-X | 8 | 500 | 71 | 136 | 185 | 300 | True |
| clickhouse | Q8 | 1 | 50 | 14 | 28 | 42 | 300 | True |
| clickhouse | Q8 | 8 | 50 | 48 | 100 | 139 | 300 | False |
| clickhouse | Q9-M | 1 | 50 | 12 | 20 | 26 | 300 | True |
| clickhouse | Q9-M | 8 | 50 | 51 | 108 | 116 | 300 | False |
| clickhouse | Q9 | 1 | 50 | 19 | 37 | 59 | 300 | True |
| clickhouse | Q9 | 8 | 50 | 39 | 102 | 131 | 300 | False |
| clickhouse | R1 | 1 | 30000 | 61 | 101 | 101 | 10 | True |
| clickhouse | R1 | 8 | 30000 | 254 | 308 | 308 | 10 | True |
