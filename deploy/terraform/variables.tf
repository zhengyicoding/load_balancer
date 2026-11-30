variable "region" {
  description = "AWS region. The account's organization SCP denies every other region."
  type        = string
  default     = "us-east-2"

  validation {
    condition     = var.region == "us-east-2"
    error_message = "Only us-east-2 is allowed in this account."
  }
}

variable "git_commit" {
  description = "Full commit hash of the public repo that every instance clones and builds. It must be pushed to origin."
  type        = string

  validation {
    condition     = can(regex("^[0-9a-f]{40}$", var.git_commit))
    error_message = "git_commit must be a full 40-character lowercase hex commit hash."
  }
}

variable "repo_url" {
  description = "Public Git repository the instances clone (anonymously, over HTTPS)."
  type        = string
  default     = "https://github.com/zhengyicoding/load_balancer.git"
}

variable "my_ip_cidr" {
  description = "Operator IP as a /32. The only source allowed to reach the LB metrics port (9100). If it changes, update it; never widen it."
  type        = string

  validation {
    condition     = can(cidrhost(var.my_ip_cidr, 0)) && endswith(var.my_ip_cidr, "/32")
    error_message = "my_ip_cidr must be a single IPv4 address as a /32, e.g. 203.0.113.7/32."
  }
}

variable "budget_email" {
  description = "Email address for the $10 budget alarm."
  type        = string

  validation {
    condition     = can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", var.budget_email))
    error_message = "budget_email must be an email address."
  }
}

variable "budget_limit_usd" {
  description = "Monthly cost budget for the alarm."
  type        = number
  default     = 10
}

variable "lb_instance_type" {
  description = "LB instance type. t3.small (2 GiB): load must stay below LB CPU saturation (M8.5 measured up to 1.37 GiB LB memory under overload)."
  type        = string
  default     = "t3.small"
}

variable "lb_container_memory" {
  description = "Docker memory limit for the LB container, so an overload OOM restarts the LB instead of starving the host."
  type        = string
  default     = "1536m"
}

variable "backend_instance_type" {
  description = "Backend instance type (launch template)."
  type        = string
  default     = "t3.micro"
}

variable "asg_min" {
  description = "Backend Auto Scaling group minimum size."
  type        = number
  default     = 2
}

variable "asg_max" {
  description = "Backend Auto Scaling group maximum size."
  type        = number
  default     = 6
}

variable "asg_desired" {
  description = "Backend Auto Scaling group desired capacity. Every apply resets the group to this value, including after target tracking has scaled it."
  type        = number
  default     = 2

  validation {
    condition     = var.asg_desired >= var.asg_min && var.asg_desired <= var.asg_max
    error_message = "asg_desired must be between asg_min and asg_max."
  }
}

variable "scaling_enabled" {
  description = "Create the CPU target-tracking policy. Set false (with asg_min = asg_max = asg_desired) to hold the pool at a fixed size during a load run."
  type        = bool
  default     = true
}

variable "cpu_target" {
  description = "Target average CPU utilization (%) for the backend Auto Scaling group."
  type        = number
  default     = 60
}

variable "instance_warmup_seconds" {
  description = "Seconds a new backend's metrics are excluded from target tracking. Covers the boot-time docker build, whose CPU spike would otherwise trigger scale-out."
  type        = number
  default     = 360
}

variable "enable_loadgen" {
  description = "Create the vegeta load-generator instance (same AZ as the LB). Off by default."
  type        = bool
  default     = false
}

variable "loadgen_instance_type" {
  description = "Load-generator instance type. vegeta used 3.3-5.3 GB when falling behind in M8.5, so 8 GiB."
  type        = string
  default     = "m7i-flex.large"
}
