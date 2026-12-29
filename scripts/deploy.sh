#!/usr/bin/env bash
# Déploie une image et revient à la version précédente si elle ne démarre pas.
# Usage : scripts/deploy.sh berth-service:1.2.0
set -euo pipefail
cd "$(dirname "$0")/.."

image=${1:?Indique une image, par exemple berth-service:1.2.0}
target=(-n berth-service deployment/server)

kubectl kustomize k8s | sed "s|image: berth-service:dev|image: $image|" | kubectl apply -f -

if ! kubectl rollout status "${target[@]}" --timeout=150s; then
  echo "La version $image ne démarre pas : retour à la précédente."
  kubectl rollout undo "${target[@]}"
  kubectl rollout status "${target[@]}" --timeout=150s
  exit 1
fi
