variable "kubeconfig" {
  description = "Fichier de connexion au cluster."
  type        = string
  default     = "~/.kube/config"
}

variable "context" {
  description = "Cluster visé dans ce fichier."
  type        = string
  default     = "minikube"
}

variable "clients" {
  description = "Clients autorisés. Un jeton est créé pour chacun."
  type        = set(string)
  default     = ["capitainerie", "agent"]
}
