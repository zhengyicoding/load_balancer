# Amazon Linux 2023 (x86_64), resolved at plan time from the public SSM parameter.
data "aws_ssm_parameter" "al2023" {
  name = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64"
}

locals {
  ami_id = nonsensitive(data.aws_ssm_parameter.al2023.value)

  common = {
    repo_url   = var.repo_url
    git_commit = var.git_commit
  }

  lb_user_data = templatefile("${path.module}/templates/lb-user-data.sh.tftpl", {
    common              = templatefile("${path.module}/templates/common.sh.tftpl", merge(local.common, { boot_log = "/var/log/lb-boot.log" }))
    git_commit          = var.git_commit
    lb_container_memory = var.lb_container_memory
  })

  backend_user_data = templatefile("${path.module}/templates/backend-user-data.sh.tftpl", {
    common     = templatefile("${path.module}/templates/common.sh.tftpl", merge(local.common, { boot_log = "/var/log/backend-boot.log" }))
    git_commit = var.git_commit
  })
}

resource "aws_instance" "lb" {
  ami                    = local.ami_id
  instance_type          = var.lb_instance_type
  subnet_id              = aws_subnet.public[0].id
  vpc_security_group_ids = [aws_security_group.lb.id]
  iam_instance_profile   = aws_iam_instance_profile.this["lb"].name
  user_data              = local.lb_user_data

  # A new commit or script means a new instance (user-data runs only at first boot).
  user_data_replace_on_change = true

  # IMDSv2 only. Hop limit 2: the LB runs in a container on Docker's bridge
  # network, one hop further, and the AWS SDK gets the role's credentials from IMDS.
  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 2
  }

  # t3 default; recorded explicitly. Surplus credits are billed (to credits on
  # the free plan), so runs stay short and the credit balance is recorded.
  credit_specification {
    cpu_credits = "unlimited"
  }

  root_block_device {
    volume_type           = "gp3"
    volume_size           = 12
    encrypted             = true
    delete_on_termination = true
  }

  tags = { Name = "lb-m9-lb", Role = "lb" }

  lifecycle {
    ignore_changes = [ami] # don't replace the LB when AL2023 publishes a new AMI
  }
}
