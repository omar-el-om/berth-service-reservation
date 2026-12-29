-- Remplit la base pour les mesures : 300 000 escales de 3 h, sans chevauchement.
-- psql "$DATABASE_URL" -f scripts/seed.sql
INSERT INTO reservation (client, idempotency_key, berth_id, ship_imo, ship_name,
                         ship_length_cm, ship_draft_cm, during, status)
SELECT 'mesure', 'mesure-' || b || '-' || n, b, '9074729', 'Navire ' || n, 9000, 500,
       tstzrange(t, t + interval '3 hours'),
       CASE WHEN n % 5 = 0 THEN 'cancelled' ELSE 'confirmed' END
FROM generate_series(1, 10) AS b,
     generate_series(0, 29999) AS n,
     LATERAL (SELECT date_trunc('day', now()) - interval '13 years' + n * interval '4 hours' AS t) AS s
ON CONFLICT DO NOTHING;
VACUUM ANALYZE reservation;
