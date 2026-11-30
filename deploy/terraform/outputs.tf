output "lb_public_dns" {
  description = "Public DNS name of the LB instance."
  value       = aws_instance.lb.public_dns
}

output "lb_url" {
  description = "LB HTTP endpoint."
  value       = "http://${aws_instance.lb.public_dns}"
}

output "metrics_url" {
  description = "LB metrics listener (/metrics, /debug/backends, /debug/pprof/), reachable only from my_ip_cidr."
  value       = "http://${aws_instance.lb.public_dns}:9100"
}

output "lb_instance_id" {
  value = aws_instance.lb.id
}

output "asg_name" {
  value = aws_autoscaling_group.backend.name
}

output "git_commit" {
  description = "Commit every instance built."
  value       = var.git_commit
}

output "loadgen_instance_id" {
  value = var.enable_loadgen ? aws_instance.loadgen[0].id : null
}
