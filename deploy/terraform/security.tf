# No port 22 anywhere: operator access is SSM Session Manager / Run Command
# (spec deviation, see SPEC.md M9). No 443: TLS is a non-goal (SPEC §6).

resource "aws_security_group" "lb" {
  name        = "lb-m9-lb"
  description = "LB: HTTP from anywhere, metrics from the operator IP only"
  vpc_id      = aws_vpc.main.id

  tags = { Name = "lb-m9-lb" }
}

resource "aws_vpc_security_group_ingress_rule" "lb_http" {
  security_group_id = aws_security_group.lb.id
  description       = "HTTP to the LB from the internet"
  ip_protocol       = "tcp"
  from_port         = 80
  to_port           = 80
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_ingress_rule" "lb_metrics" {
  security_group_id = aws_security_group.lb.id
  description       = "LB metrics, /debug/backends and pprof from the operator IP only"
  ip_protocol       = "tcp"
  from_port         = 9100
  to_port           = 9100
  cidr_ipv4         = var.my_ip_cidr
}

resource "aws_vpc_security_group_egress_rule" "lb_all" {
  security_group_id = aws_security_group.lb.id
  description       = "Backends, EC2 API, SSM, package and image downloads"
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_security_group" "backend" {
  name        = "lb-m9-backend"
  description = "Backends: :9000 from the LB SG only"
  vpc_id      = aws_vpc.main.id

  tags = { Name = "lb-m9-backend" }
}

resource "aws_vpc_security_group_ingress_rule" "backend_from_lb" {
  security_group_id            = aws_security_group.backend.id
  description                  = "Proxied requests and health probes from the LB"
  ip_protocol                  = "tcp"
  from_port                    = 9000
  to_port                      = 9000
  referenced_security_group_id = aws_security_group.lb.id
}

resource "aws_vpc_security_group_egress_rule" "backend_all" {
  security_group_id = aws_security_group.backend.id
  description       = "SSM, package and image downloads (no NAT; public IP for egress only)"
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_security_group" "loadgen" {
  count = var.enable_loadgen ? 1 : 0

  name        = "lb-m9-loadgen"
  description = "Load generator: no inbound"
  vpc_id      = aws_vpc.main.id

  tags = { Name = "lb-m9-loadgen" }
}

resource "aws_vpc_security_group_egress_rule" "loadgen_all" {
  count = var.enable_loadgen ? 1 : 0

  security_group_id = aws_security_group.loadgen[0].id
  description       = "LB, SSM, package downloads"
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
}
