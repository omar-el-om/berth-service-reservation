# Architecture

```mermaid
flowchart LR
    C[Clients gRPC] --> S1[Serveur Go]
    C --> S2[Serveur Go]
    S1 --> P[(PostgreSQL<br>source de vérité)]
    S2 --> P
    S1 --> R[(Redis<br>cache, débit)]
    S2 --> R
    P -. LISTEN / NOTIFY .-> S1
    P -. LISTEN / NOTIFY .-> S2
    M[Prometheus] --> S1
    M --> S2
    G[Grafana] --> M
```

## Découpage du code

| Dossier | Rôle |
|---|---|
| `internal/booking` | Règles métier. Ne connaît ni la base, ni Redis, ni gRPC |
| `internal/postgres` | Enregistrement, migrations, événements |
| `internal/redisx` | Cache et limite de débit |
| `internal/grpcapi` | Traduction gRPC, authentification, suivi en direct |
| `internal/telemetry` | Mesures pour Prometheus |
| `cmd/server` | Assemblage et arrêt en douceur |

`booking` définit les interfaces `Store` et `Cache`. Les autres paquets les remplissent :
les règles se testent donc sans base de données.

## Pourquoi il n'y a jamais de double réservation

```sql
EXCLUDE USING gist (berth_id WITH =, during WITH &&) WHERE (status = 'confirmed')
```

PostgreSQL refuse deux périodes qui se chevauchent sur un même quai. La règle est dans la
base : une course entre deux serveurs ou un bug dans le code Go ne peuvent pas la
contourner.

Vérifier d'abord puis insérer ne suffirait pas : deux serveurs peuvent vérifier au même
moment et voir tous les deux un créneau libre.

En plus, chaque réservation verrouille la ligne de son quai. Les demandes sur un quai
passent l'une après l'autre, et les autres quais ne sont pas ralentis.

## Pourquoi le cache n'est jamais faux longtemps

Le problème classique :

1. A lit la base : le quai est libre.
2. B réserve et vide le cache.
3. A écrit « libre » dans le cache. Le cache est faux.

Ici, chaque quai a un numéro de version qui augmente dans la même transaction que la
réservation, et la clé du cache contient ce numéro. À l'étape 3, A écrit sous l'ancienne
version, que plus personne ne lit.

L'invalidation passe par deux chemins : le serveur qui écrit, puis `NOTIFY`, que PostgreSQL
envoie seulement si la transaction est validée. Si le serveur s'arrête juste après avoir
écrit, les autres sont quand même prévenus. En dernier recours, le contenu expire en 30 s.

Le cache sert à afficher. **Il ne décide jamais d'une réservation.**

## Demandes répétées

Un client qui ne reçoit pas de réponse doit pouvoir réessayer. Il envoie la même
`idempotency_key` et reçoit la même réservation. La même clé avec une demande différente est
refusée avec `ALREADY_EXISTS`.

## En cas de panne

| Panne | Effet |
|---|---|
| Redis | Lectures plus lentes, limite de débit suspendue, réservations normales |
| Un serveur | Les autres continuent. Les appels en cours se terminent si l'arrêt est normal |
| PostgreSQL | Le service n'est plus « prêt », Kubernetes ne lui envoie plus de trafic |
| Connexion `LISTEN` perdue | Les suivis en direct sont fermés : le client relit l'état puis se reconnecte |

## Limites connues

- Les réservations d'un même quai se font une par une. C'est voulu, mais cela limite le
  débit sur un quai très demandé.
- Le trafic n'est pas chiffré par le service. En production, il faut du TLS, dans le
  serveur ou avec un maillage de services.
- Les jetons sont fixes et lus au démarrage. Pour en changer un, il faut redémarrer.
- PostgreSQL et Redis n'ont qu'une instance dans les fichiers Kubernetes de démonstration.
