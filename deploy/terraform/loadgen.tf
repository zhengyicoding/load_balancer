# Optional vegeta load generator (enable_loadgen = true), in the LB's subnet and
# AZ so the measured path is LB + backends, not cross-AZ client latency.

locals {
  vegeta_version = "v12.12.0" # same as the Makefile's VEGETA_VERSION
  vegeta_sha256  = "e7ce26c8fa4b9e1a3668aa7f82a4d77fca6a6d955f8dd5e843816115cc568450"
}

resource "aws_instance" "loadgen" {
  count = var.enable_loadgen ? 1 : 0

  ami                    = local.ami_id
  instance_type          = var.loadgen_instance_type
  subnet_id              = aws_subnet.public[0].id
  vpc_security_group_ids = [aws_security_group.loadgen[0].id]
  iam_instance_profile   = aws_iam_instance_profile.this["loadgen"].name

  user_data = templatefile("${path.module}/templates/loadgen-user-data.sh.tftpl", {
    vegeta_version = local.vegeta_version
    vegeta_sha256  = local.vegeta_sha256
  })
  user_data_replace_on_change = true

  metadata_options {
    http_endpoint = "enabled"
    http_tokens   = "required"
  }

  root_block_device {
    volume_type           = "gp3"
    volume_size           = 16
    encrypted             = true
    delete_on_termination = true
  }

  tags = { Name = "lb-m9-loadgen", Role = "loadgen" }

  lifecycle {
    ignore_changes = [ami]
  }
}
