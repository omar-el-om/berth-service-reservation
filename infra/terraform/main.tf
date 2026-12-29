# Prépare un cluster Kubernetes existant : espace de noms, secrets et quota.
# L'application elle-même est déployée par scripts/deploy.sh.

terraform {
  required_version = ">= 1.6"
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.35"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }
}

provider "kubernetes" {
  config_path    = var.kubeconfig
  config_context = var.context
}

resource "kubernetes_namespace" "this" {
  metadata {
    name = "berth-service"
    labels = {
      "pod-security.kubernetes.io/enforce" = "baseline"
      "pod-security.kubernetes.io/warn"    = "restricted"
    }
  }
}

resource "random_password" "postgres" {
  length  = 32
  special = false # le mot de passe entre dans une adresse de connexion
}

resource "random_password" "client" {
  for_each = var.clients
  length   = 40
  special  = false
}

resource "kubernetes_secret" "this" {
  metadata {
    name      = "berth-service"
    namespace = kubernetes_namespace.this.metadata[0].name
  }
  data = {
    "postgres-password" = random_password.postgres.result
    "api-tokens" = join(",", [
      for name in sort(tolist(var.clients)) : "${name}:${random_password.client[name].result}"
    ])
  }
}

resource "kubernetes_resource_quota" "this" {
  metadata {
    name      = "berth-service"
    namespace = kubernetes_namespace.this.metadata[0].name
  }
  spec {
    hard = {
      pods              = "20"
      "requests.cpu"    = "4"
      "requests.memory" = "4Gi"
    }
  }
}
