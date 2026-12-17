#!/usr/bin/env bash
# Deletes the load test environment: the machines with MongoDB and its data,
# the network, and the bucket of programs. Nothing keeps costing afterwards.
set -euo pipefail

export AWS_REGION=${AWS_REGION:-ap-south-1}
stack=${STACK:-llmtrace-loadtest}
account=$(aws sts get-caller-identity --query Account --output text)
bucket="llmtrace-loadtest-$account-$AWS_REGION"

echo "Deleting the stack $stack in $AWS_REGION, with the data in its MongoDB."
aws cloudformation delete-stack --stack-name "$stack"
aws cloudformation wait stack-delete-complete --stack-name "$stack"
if aws s3api head-bucket --bucket "$bucket" 2>/dev/null; then
  aws s3 rm --only-show-errors --recursive "s3://$bucket"
  aws s3api delete-bucket --bucket "$bucket"
fi
echo "Deleted."
