#!/usr/bin/env bash
# Runs a load test on AWS: the load generator on its own machine asks the
# chatbot questions at the planned rate. Watch it live on the dashboard; this
# script prints the summary when the test ends.
#
#   infra/aws-loadtest/load.sh PLAN [NAME]
#   infra/aws-loadtest/load.sh 2m:500,5m:3000,3m:3000 "3,000 a second"
#
# Each stage of PLAN moves to a rate of questions a second over a time:
# 2m:500 rises to 500 a second over two minutes.
set -euo pipefail

plan=${1:?Name a plan, such as 2m:500,5m:3000,3m:3000}
name=${2:-$plan}
export AWS_REGION=${AWS_REGION:-ap-south-1}
stack=${STACK:-llmtrace-loadtest}
case "$plan$name" in *"'"*) echo "Leave quotes out of the plan and the name." >&2; exit 1 ;; esac

output() { aws cloudformation describe-stacks --stack-name "$stack" --query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue" --output text; }
driver=$(output DriverInstance)

# How long the plan lasts, in seconds, so that Systems Manager waits for it.
seconds=0
IFS=, read -ra stages <<< "$plan"
for stage in "${stages[@]}"; do
  last=${stage%%:*}
  case "$last" in
    *h) seconds=$((seconds + ${last%h} * 3600)) ;;
    *m) seconds=$((seconds + ${last%m} * 60)) ;;
    *s) seconds=$((seconds + ${last%s})) ;;
    *) echo "Write each stage's time with h, m or s, such as 2m:500." >&2; exit 1 ;;
  esac
done

command=$(aws ssm send-command --instance-ids "$driver" --document-name AWS-RunShellScript \
  --comment "llmtrace load test" --timeout-seconds 600 \
  --parameters "{\"commands\":[\"/usr/local/bin/run-load '$plan' '$name'\"],\"executionTimeout\":[\"$((seconds + 900))\"]}" \
  --query Command.CommandId --output text)
echo "Started: $plan, about $((seconds / 60)) minutes. Watch it on $(output Dashboard)"

while true; do
  sleep 15
  status=$(aws ssm get-command-invocation --command-id "$command" --instance-id "$driver" --query Status --output text 2>/dev/null || echo Pending)
  case "$status" in
    Pending|InProgress|Delayed) ;;
    *) break ;;
  esac
done
aws ssm get-command-invocation --command-id "$command" --instance-id "$driver" --query StandardOutputContent --output text
echo "The test $status."
[ "$status" = Success ]
