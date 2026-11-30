# Shared helpers for the M9 AWS scripts (sourced, not run). Reads Terraform
# outputs from deploy/terraform; AWS calls use AWS_PROFILE (default lb-project)
# in us-east-2. Every script saves raw output under bench/out/aws-<name>-<ts>/.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

export AWS_PROFILE=${AWS_PROFILE:-lb-project}
export AWS_REGION=us-east-2
TF=(terraform -chdir=deploy/terraform)

now_ms() { perl -MTime::HiRes=time -e 'printf "%d\n", time*1000'; }
utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }
log() { echo "$(utc) $*"; }

need_aws() {
	if ! aws sts get-caller-identity --query Arn --output text >/dev/null 2>&1; then
		echo "AWS credentials for profile $AWS_PROFILE are missing or expired. Run: aws login --profile $AWS_PROFILE" >&2
		exit 3
	fi
}

tf_out() { "${TF[@]}" output -raw "$1"; }

load_outputs() {
	LB_URL=$(tf_out lb_url)
	METRICS_URL=$(tf_out metrics_url)
	LB_INSTANCE=$(tf_out lb_instance_id)
	ASG=$(tf_out asg_name)
	COMMIT=$(tf_out git_commit)
}

# The metrics port is open to my_ip_cidr only. If it is unreachable, the
# operator's IP has probably changed: stop and update my_ip_cidr (never widen it).
check_metrics() {
	if ! curl -sf -m 5 -o /dev/null "$METRICS_URL/metrics"; then
		echo "Cannot reach $METRICS_URL. If your IP changed, update my_ip_cidr (current public IP: $(curl -s -m 5 https://checkip.amazonaws.com || echo unknown)) and re-apply; do not widen the rule." >&2
		exit 4
	fi
}

# scrape FILE: save the LB's /metrics (includes lb_requests_total).
scrape() { curl -sf -m 5 -o "$1" "$METRICS_URL/metrics"; }

new_out() { # name
	OUT=bench/out/aws-$1-$(date -u +%Y%m%dT%H%M%SZ)
	mkdir -p "$OUT"
	{
		echo "date_utc=$(utc)"
		echo "commit_deployed=$COMMIT"
		echo "commit_local=$(git rev-parse HEAD)"
		echo "region=$AWS_REGION"
		echo "lb_url=$LB_URL"
		echo "lb_instance=$LB_INSTANCE"
		echo "asg=$ASG"
		echo "client=laptop ($(uname -sm)), over the internet"
	} >"$OUT/env.txt"
}

build_awsstat() {
	BIN=$(mktemp -d)
	trap 'rm -rf "$BIN"' EXIT
	go build -o "$BIN/awsstat" ./bench/awsstat
	AWSSTAT=$BIN/awsstat
}

# ssm_run INSTANCE_ID 'shell commands': runs them via SSM Run Command
# (AWS-RunShellScript) and prints stdout (then stderr, if any).
ssm_run() {
	local params id status
	params=$(jq -nc --arg c "$2" '{commands: [$c]}')
	id=$(aws ssm send-command --instance-ids "$1" --document-name AWS-RunShellScript \
		--parameters "$params" --query Command.CommandId --output text)
	for _ in $(seq 1 60); do
		status=$(aws ssm get-command-invocation --command-id "$id" --instance-id "$1" \
			--query Status --output text 2>/dev/null || echo Pending)
		case "$status" in Pending | InProgress | Delayed) sleep 2 ;; *) break ;; esac
	done
	aws ssm get-command-invocation --command-id "$id" --instance-id "$1" \
		--query '[StandardOutputContent, StandardErrorContent]' --output text
	[ "$status" = Success ] || echo "(ssm status: $status)" >&2
}
