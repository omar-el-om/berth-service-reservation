# Performances

Mesures prises sur une machine virtuelle à 2 cœurs, où tournaient **en même temps** le
service, PostgreSQL, Redis et l'outil de charge. Elles servent à comparer, pas à annoncer un
débit maximal. Relance-les sur ta machine avant de citer un chiffre.

## Index

Recherche des escales d'un quai sur 7 jours, parmi 300 000 réservations.

| Index | Durée médiane |
|---|---:|
| Aucun | 23,8 ms |
| B-tree sur `berth_id` | 6,9 ms |
| **GiST sur `(berth_id, during)`** | **0,27 ms** |

Le B-tree trouve le quai, puis doit lire toutes ses escales. Le GiST comprend les
périodes : il va directement aux bonnes. Cet index est aussi celui qui interdit les
chevauchements, il ne coûte donc rien de plus.

## Cache

50 clients simultanés, lecture des créneaux libres.

| | Appels par seconde | p50 | p95 | p99 |
|---|---:|---:|---:|---:|
| Sans cache | 6 574 | 7,1 ms | 13,9 ms | 17,8 ms |
| Avec cache | 10 339 | 4,4 ms | 9,1 ms | 11,7 ms |

Le gain est modéré (+57 %) car l'index rend déjà la requête très rapide. L'autre
bénéfice compte autant : PostgreSQL ne reçoit presque plus de lectures.

## Contention

50 clients qui se disputent 240 créneaux : 2 223 demandes par seconde, p99 de 38 ms.
Sur 17 815 demandes, 90 acceptées, les autres refusées proprement, aucune erreur.

## Refaire les mesures

```bash
docker compose up -d
docker compose exec -T postgres psql -U berth berth < scripts/seed.sql
export BERTH_TOKEN=...                       # le jeton de ton fichier .env
RATE_PER_SECOND=0 docker compose up -d server # retire la limite de débit
go run ./cmd/loadtest -mode read
go run ./cmd/loadtest -mode contention
CACHE_ENABLED=false RATE_PER_SECOND=0 docker compose up -d server
go run ./cmd/loadtest -mode read
```

Pour les index : `DATABASE_URL=... scripts/index_benchmark.sh` (il faut `psql`).

Avec k6, contre le serveur sans limite de débit :

```bash
k6 run -e BERTH_TOKEN=$BERTH_TOKEN loadtest/reserve.js
```

Pour retirer les données de mesure :

```bash
docker compose exec postgres psql -U berth berth -c "DELETE FROM reservation WHERE client = 'mesure'"
```
