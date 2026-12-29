#!/usr/bin/env bash
# Compare la recherche de créneaux avec trois index, sur les données de seed.sql.
# Usage : DATABASE_URL=... scripts/index_benchmark.sh
set -euo pipefail

QUERY="SELECT lower(during), upper(during) FROM reservation
       WHERE berth_id = 3 AND status = 'confirmed'
         AND during && tstzrange(now(), now() + interval '7 days') ORDER BY 1"

measure() { # nom, commandes de préparation
  # Tout est annulé à la fin : la vraie table n'est pas modifiée.
  psql "$DATABASE_URL" -qAt <<SQL | grep 'Execution Time' | sort -t: -k2 -n | sed -n '3p' |
BEGIN;
$2
ANALYZE reservation;
$(for _ in 1 2 3 4 5; do echo "EXPLAIN (ANALYZE, BUFFERS OFF) $QUERY;"; done)
ROLLBACK;
SQL
    awk -v name="$1" '{ printf "%-34s %8.3f ms\n", name, $3 }'
}

DROP="ALTER TABLE reservation DROP CONSTRAINT reservation_no_overlap;"
measure "Sans index utile" "$DROP"
measure "B-tree (berth_id)" "$DROP CREATE INDEX ON reservation (berth_id);"
measure "GiST (berth_id, during), le choix" ""
