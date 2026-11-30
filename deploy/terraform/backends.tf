resource "aws_launch_template" "backend" {
  name                   = "lb-m9-backend"
  image_id               = local.ami_id
  instance_type          = var.backend_instance_type
  vpc_security_group_ids = [aws_security_group.backend.id]
  user_data              = base64encode(local.backend_user_data)
  update_default_version = true

  iam_instance_profile {
    name = aws_iam_instance_profile.this["backend"].name
  }

  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 2
  }

  credit_specification {
    cpu_credits = "unlimited"
  }

  block_device_mappings {
    device_name = "/dev/xvda"

    ebs {
      volume_type           = "gp3"
      volume_size           = 10
      encrypted             = true
      delete_on_termination = true
    }
  }

  # lb-pool=main is what the LB's EC2 discovery filters on.
  tag_specifications {
    resource_type = "instance"
    tags          = { Name = "lb-m9-backend", Role = "backend", "lb-pool" = "main" }
  }

  tag_specifications {
    resource_type = "volume"
    tags          = { Name = "lb-m9-backend", Role = "backend" }
  }
}

resource "aws_autoscaling_group" "backend" {
  name                = "lb-m9-backend"
  min_size            = var.asg_min
  max_size            = var.asg_max
  desired_capacity    = var.asg_desired
  vpc_zone_identifier = aws_subnet.public[*].id

  # EC2 status checks only: application health is the LB's job (it keeps a
  # booting or failing backend out of rotation). The grace period covers the
  # boot-time docker build.
  health_check_type         = "EC2"
  health_check_grace_period = var.instance_warmup_seconds

  # Excludes a new instance's CPU (the docker build) from target tracking.
  default_instance_warmup = var.instance_warmup_seconds

  launch_template {
    id      = aws_launch_template.backend.id
    version = aws_launch_template.backend.latest_version
  }

  instance_refresh {
    strategy = "Rolling"
    preferences {
      min_healthy_percentage = 50
    }
  }

  tag {
    key                 = "lb-pool"
    value               = "main"
    propagate_at_launch = true
  }

  tag {
    key                 = "Name"
    value               = "lb-m9-backend"
    propagate_at_launch = true
  }
}

resource "aws_autoscaling_policy" "backend_cpu" {
  count = var.scaling_enabled ? 1 : 0

  name                   = "lb-m9-backend-cpu-${var.cpu_target}"
  autoscaling_group_name = aws_autoscaling_group.backend.name
  policy_type            = "TargetTrackingScaling"

  target_tracking_configuration {
    predefined_metric_specification {
      predefined_metric_type = "ASGAverageCPUUtilization"
    }
    target_value = var.cpu_target
  }
}
