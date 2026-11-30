# One VPC, two public subnets in two AZs, no NAT Gateway.
#
# SPEC M9 allows either VPC endpoints for private backends or public-subnet
# backends whose SG only admits the LB. This uses the latter: the backends
# need outbound internet at boot (dnf, GitHub, Docker Hub, the Go module
# proxy), a NAT Gateway costs about $0.045/h plus data, and endpoints cannot
# reach GitHub or Docker Hub. The backends get public IPs for egress only;
# their security group allows nothing inbound except :9000 from the LB SG.

data "aws_availability_zones" "available" {
  state = "available"
}

locals {
  azs = slice(data.aws_availability_zones.available.names, 0, 2)
}

resource "aws_vpc" "main" {
  cidr_block           = "10.20.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true

  tags = { Name = "lb-m9" }
}

resource "aws_internet_gateway" "main" {
  vpc_id = aws_vpc.main.id

  tags = { Name = "lb-m9" }
}

resource "aws_subnet" "public" {
  count = 2

  vpc_id                  = aws_vpc.main.id
  availability_zone       = local.azs[count.index]
  cidr_block              = cidrsubnet(aws_vpc.main.cidr_block, 8, count.index)
  map_public_ip_on_launch = true

  tags = { Name = "lb-m9-public-${local.azs[count.index]}" }
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.main.id

  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.main.id
  }

  tags = { Name = "lb-m9-public" }
}

resource "aws_route_table_association" "public" {
  count = 2

  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}
