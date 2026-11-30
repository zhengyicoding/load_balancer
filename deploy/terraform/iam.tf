# The LB's only application permission is ec2:DescribeInstances (EC2
# discovery). That action supports no resource-level scoping, so the resource
# is "*". Every role also gets AmazonSSMManagedInstanceCore, which is for
# operator access (Session Manager / Run Command, replacing SSH), not for the
# applications.

data "aws_iam_policy_document" "ec2_assume" {
  statement {
    actions = ["sts:AssumeRole"]

    principals {
      type        = "Service"
      identifiers = ["ec2.amazonaws.com"]
    }
  }
}

data "aws_iam_policy" "ssm_core" {
  arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

locals {
  roles = merge(
    { lb = "lb-m9-lb", backend = "lb-m9-backend" },
    var.enable_loadgen ? { loadgen = "lb-m9-loadgen" } : {},
  )
}

resource "aws_iam_role" "this" {
  for_each = local.roles

  name               = each.value
  assume_role_policy = data.aws_iam_policy_document.ec2_assume.json
}

resource "aws_iam_role_policy_attachment" "ssm_core" {
  for_each = local.roles

  role       = aws_iam_role.this[each.key].name
  policy_arn = data.aws_iam_policy.ssm_core.arn
}

resource "aws_iam_instance_profile" "this" {
  for_each = local.roles

  name = each.value
  role = aws_iam_role.this[each.key].name
}

data "aws_iam_policy_document" "lb_discovery" {
  statement {
    sid       = "EC2Discovery"
    actions   = ["ec2:DescribeInstances"]
    resources = ["*"]
  }
}

resource "aws_iam_role_policy" "lb_discovery" {
  name   = "ec2-describe-instances"
  role   = aws_iam_role.this["lb"].id
  policy = data.aws_iam_policy_document.lb_discovery.json
}
