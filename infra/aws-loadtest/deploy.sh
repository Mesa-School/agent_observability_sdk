#!/usr/bin/env bash
# Creates the load test environment on AWS, or updates it after a change.
#
#   infra/aws-loadtest/deploy.sh
#
# Needs the AWS CLI, signed in, and the programs built for Linux on arm64 by
# make aws-programs in sdk/laravel-go. Settings, all optional:
#
#   AWS_PROFILE      the profile to use
#   AWS_REGION       ap-south-1 unless set
#   STACK            llmtrace-loadtest unless set
#   ALLOWED_CIDR     who may open the dashboard: your IP address unless set
#   APP_TYPE         the machine of the chatbot, c7g.2xlarge unless set
#   MONGO_TYPE       the machine of MongoDB, m7g.xlarge unless set
#   DRIVER_TYPE      the machine of the load generator, c7g.2xlarge unless set
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
programs="$here/../../sdk/laravel-go/bin/linux-arm64"
export AWS_REGION=${AWS_REGION:-ap-south-1}
stack=${STACK:-llmtrace-loadtest}

for program in chatbot mockllm loadgen; do
  if [ ! -f "$programs/$program" ]; then
    echo "$programs/$program is missing. Build the programs first: make aws-programs, in sdk/laravel-go." >&2
    exit 1
  fi
done

account=$(aws sts get-caller-identity --query Account --output text)
bucket="llmtrace-loadtest-$account-$AWS_REGION"
if ! aws s3api head-bucket --bucket "$bucket" 2>/dev/null; then
  echo "Creating the bucket $bucket for the programs."
  aws s3api create-bucket --bucket "$bucket" --create-bucket-configuration "LocationConstraint=$AWS_REGION" > /dev/null
  aws s3api put-public-access-block --bucket "$bucket" \
    --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
fi
echo "Uploading the programs."
for program in chatbot mockllm loadgen; do
  aws s3 cp --only-show-errors "$programs/$program" "s3://$bucket/llmtrace/$program"
done

cidr=${ALLOWED_CIDR:-$(curl -fsS https://checkip.amazonaws.com | tr -d '[:space:]')/32}
echo "Creating or updating the stack $stack in $AWS_REGION. The dashboard opens to $cidr only."
aws cloudformation deploy --stack-name "$stack" --template-file "$here/template.yaml" --capabilities CAPABILITY_IAM \
  --no-fail-on-empty-changeset --parameter-overrides \
  "AllowedCidr=$cidr" "Bucket=$bucket" \
  "AppInstanceType=${APP_TYPE:-c7g.2xlarge}" "MongoInstanceType=${MONGO_TYPE:-m7g.xlarge}" "DriverInstanceType=${DRIVER_TYPE:-c7g.2xlarge}"

dashboard=$(aws cloudformation describe-stacks --stack-name "$stack" --query "Stacks[0].Outputs[?OutputKey=='Dashboard'].OutputValue" --output text)
echo
echo "Ready. The machines take two or three minutes more to install MongoDB and start the chatbot."
echo "  Dashboard:  $dashboard"
echo "  Run a test: infra/aws-loadtest/load.sh 2m:500,5m:3000,3m:3000"
echo "  Delete it:  infra/aws-loadtest/destroy.sh"
