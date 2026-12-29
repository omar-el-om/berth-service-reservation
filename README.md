# Berth Service

[![CI](https://github.com/omar-el-om/berth-service-reservation/actions/workflows/ci.yml/badge.svg)](https://github.com/omar-el-om/berth-service-reservation/actions/workflows/ci.yml)

Service gRPC qui attribue les quais d'un port aux navires en temps réel, **sans jamais
réserver un quai deux fois**, même quand des centaines de demandes arrivent ensemble.

Projet personnel. Le port et ses données sont fictifs.

## Points forts

- **Aucune double réservation** : la règle est garantie par PostgreSQL. Un test envoie 200
  demandes simultanées pour le même créneau : 1 acceptée, 199 refusées.
- **Lecture rapide** : un index adapté fait passer une recherche de 23,8 ms à 0,27 ms sur
  300 000 réservations.
- **Cache toujours cohérent** : Redis accélère les lectures, et sa panne n'arrête rien.
- **Demandes répétables** : une coupure réseau ne crée pas de doublon.
- **Suivi en direct** : chaque changement est diffusé aux clients connectés.
- **Exploitation** : Kubernetes, retour arrière automatique, tableau de bord et alertes testées.

## Démarrage

Il faut [Docker Desktop](https://www.docker.com/products/docker-desktop/).

```bash
cp .env.example .env          # puis change les valeurs
docker compose up --build -d
```

Essaie avec le client fourni, en remplaçant le jeton par celui de ton `.env` (la partie
après `demo:`) :

```bash
alias berthctl='docker compose exec -e BERTH_TOKEN=change-moi-aussi-svp server /berthctl'

berthctl berths
berthctl reserve -name "Étoile du Nord" -length 180 -draft 9
berthctl free -berth 4 -days 2
berthctl watch       # dans un deuxième terminal, puis réserve dans le premier
```

| Adresse | Contenu |
|---|---|
| `localhost:50051` | API gRPC (réflexion activée, utilisable avec Postman) |
| <http://localhost:9090/metrics> | Mesures du service |
| <http://localhost:3000> | Grafana, utilisateur `admin` |
| <http://localhost:9091/alerts> | Alertes Prometheus |

## API

Le contrat complet est dans [`berth.proto`](proto/berth/v1/berth.proto).

| Méthode | Rôle |
|---|---|
| `ListBerths` | Quais adaptés à une taille de navire |
| `GetAvailability` | Créneaux libres d'un quai |
| `Reserve` | Réserve un quai précis, ou le mieux adapté |
| `GetReservation`, `CancelReservation` | Lit ou annule |
| `WatchReservations` | Flux des changements en direct |

Chaque appel porte l'en-tête `authorization: Bearer <jeton>`. Un client ne voit que ses
propres réservations, sauf dans le flux en direct, qui montre l'activité de tout le port.

## Technologies

Go, gRPC, Protocol Buffers, PostgreSQL 16, Redis 7 (Lua), Docker, Kubernetes, Terraform,
Prometheus, Grafana, k6, GitHub Actions.

## Tests

```bash
export TEST_DATABASE_URL=postgres://berth:MOT_DE_PASSE@localhost:5432/berth_test
go test -race ./...
```

La base `berth_test` doit exister : `docker compose exec postgres createdb -U berth berth_test`.
Pour Redis, lance `docker run --rm -d -p 6379:6379 redis:7-alpine`. Sans
`TEST_DATABASE_URL`, seuls les tests sans base sont exécutés.

## Documentation

- [Architecture et garanties](docs/architecture.md)
- [Performances mesurées](docs/performance.md)
- [Déploiement et retour arrière](docs/deploiement.md)

## Licence

[MIT](LICENSE)
