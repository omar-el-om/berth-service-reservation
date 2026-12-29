output "client_tokens" {
  description = "Jetons à transmettre : terraform output -json client_tokens"
  value       = { for name, password in random_password.client : name => password.result }
  sensitive   = true
}
