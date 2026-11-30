# M9: AWS deployment of the LB and an auto-scaling backend pool.
# State is local (terraform.tfstate, gitignored). Credentials come from the
# environment only: the Makefile exports AWS_PROFILE (default lb-project).
terraform {
  required_version = ">= 1.14"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "= 6.73.0"
    }
  }
}

provider "aws" {
  region = var.region

  default_tags {
    tags = {
      Project   = "load-balancer"
      Milestone = "M9"
      ManagedBy = "terraform"
    }
  }
}
