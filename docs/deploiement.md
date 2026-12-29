# Déploiement sur Kubernetes

## En local, avec Minikube

```bash
minikube start
minikube addons enable metrics-server     # nécessaire à l'ajustement automatique
eval $(minikube docker-env)               # construit l'image dans Minikube
docker build -t berth-service:dev .

kubectl apply -f k8s/namespace.yaml
kubectl -n berth-service create secret generic berth-service \
  --from-literal=postgres-password="$(openssl rand -hex 16)" \
  --from-literal=api-tokens="demo:$(openssl rand -hex 20)"
scripts/deploy.sh berth-service:dev
kubectl -n berth-service port-forward service/server 50051:50051
```

Terraform peut créer l'espace de noms et les secrets à la place des deux commandes
`kubectl` du milieu :

```bash
cd infra/terraform
terraform init && terraform apply
terraform output -json client_tokens
```

Ne lance pas les deux méthodes sur le même cluster.

## Mise à jour sans interruption

1. Kubernetes démarre une nouvelle instance.
2. Il attend que `/readyz` réponde, donc que PostgreSQL soit joignable.
3. Il retire une ancienne instance du trafic, patiente 5 s, puis lui demande de s'arrêter.
4. L'ancienne termine ses appels en cours avant de quitter.

## Retour en arrière

`scripts/deploy.sh` attend que la nouvelle version soit saine. Sinon, il lance
`kubectl rollout undo` et se termine en erreur. À la main :

```bash
kubectl -n berth-service rollout undo deployment/server
```

Le retour en arrière concerne le code, pas la base. Une migration doit donc rester compatible
avec la version précédente : ajouter une colonne d'abord, supprimer l'ancienne plus tard.

## Vérifié à chaque modification

La CI crée un cluster Kubernetes jetable avec [kind](https://kind.sigs.k8s.io/), prépare les
secrets avec Terraform, déploie le service et l'appelle. Elle déploie ensuite une image qui
n'existe pas et contrôle que l'ancienne version revient seule.

Elle ne publie rien : aucun serveur public n'est relié au projet.
