# Load test on AWS

Runs the [Laravel Go chatbot](../../sdk/laravel-go/examples/chatbot) with the llmtrace SDK on its own machine, and sends it up to thousands of questions a second. You watch it live on the chatbot's **Load test** page: questions a minute, answer time, CPU, and how many spans reached MongoDB.

The model is simulated, so a million questions cost nothing in tokens. It answers like a fast hosted model, in about 2 seconds, and fails 1 call in 500.

```mermaid
flowchart LR
    you["Your terminal<br/>deploy.sh, load.sh"] -- "CloudFormation,<br/>Systems Manager" --> driver
    browser["Your browser"] -- "port 8000,<br/>your IP only" --> app
    subgraph vpc["One VPC in ap-south-1"]
        driver["<b>Load machine</b><br/>load generator,<br/>simulated model"] -- "questions" --> app["<b>App machine</b><br/>chatbot and SDK,<br/>under test"]
        app -- "model calls" --> driver
        app -- "spans, server samples" --> mongo[("<b>MongoDB machine</b>")]
        driver -- "what it sent" --> mongo
    end

    classDef test fill:#9c5530,stroke:#9c5530,color:#fff
    classDef db fill:#00684A,stroke:#00684A,color:#fff
    class app test
    class mongo db
```

The load generator and the model share a machine so that the app machine does only what a real server would: take requests, call the model, and trace.

## What it costs

On-demand prices in Mumbai (`ap-south-1`), for the default machines. All are Graviton (arm64).

| Machine | Type | USD an hour |
|---|---|---|
| App: chatbot and SDK | `c7g.2xlarge`, 8 vCPU, 16 GB | 0.20 |
| MongoDB, 100 GB gp3 disk at 6,000 IOPS | `m7g.xlarge`, 4 vCPU, 16 GB | 0.12 |
| Load generator and model | `c7g.2xlarge`, 8 vCPU, 16 GB | 0.20 |
| Disks and three public IPv4 addresses | | about 0.06 |
| **All** | | **about 0.57** |

A two-hour session costs about 1.15 USD. It keeps costing until you run `destroy.sh`, whether you test or not.

Change the machines with `APP_TYPE`, `MONGO_TYPE` and `DRIVER_TYPE` when you deploy.

## Before you start

- The [AWS CLI](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html) v2, signed in to the account to use. Set `AWS_PROFILE` if it isn't the default profile.
- Rights to create a CloudFormation stack with EC2 machines, a VPC, an IAM role, and an S3 bucket.
- 20 vCPUs of on-demand standard machines in the region. New accounts sometimes have less. Check it under **Service Quotas** > **Amazon EC2** > *Running On-Demand Standard instances*.
- Go and `make`, to build the programs. On Windows, use Ubuntu ([WSL](https://learn.microsoft.com/windows/wsl/install)) for those, and Git Bash or Ubuntu for the scripts, wherever the AWS CLI is signed in.

## Run a test

**1. Build the programs** for Linux on arm64, in `sdk/laravel-go`:

```shell
make aws-programs
```

**2. Create the machines.** From the repository's root:

```shell
infra/aws-loadtest/deploy.sh
```

It uploads the programs to a private S3 bucket, creates the stack, and prints the dashboard's address. MongoDB and the chatbot need two or three minutes more to start. Run `deploy.sh` again after you change a program, or when your IP address has changed.

**3. Open the dashboard** at the address it printed, on the **Load test** page.

**4. Send questions.** Each stage of a plan moves to a rate, in questions a second, over a time. `2m:500` rises to 500 a second over two minutes:

```shell
infra/aws-loadtest/load.sh 2m:500,5m:3000,3m:3000 "Up to 3,000 a second"
```

The charts move every 5 seconds. When the plan ends, `load.sh` prints a summary, and the run stays on the Load test page under **Runs**.

**5. Delete everything** when you are done:

```shell
infra/aws-loadtest/destroy.sh
```

It deletes the machines, the MongoDB data, the network and the bucket. Nothing keeps costing afterwards.

## Plans to try

| Plan | What it shows | Questions |
|---|---|---|
| `2m:500,5m:500` | A steady load, as a warm-up | about 180,000 |
| `2m:1000,10m:1000` | Whether 1,000 a second holds for 10 minutes | about 660,000 |
| `2m:500,5m:3000,3m:3000` | Where the first limit is | about 1.1 million |
| `5m:2000,20m:2000` | A long run at 2,000 a second | about 2.7 million |

Each question makes 4 spans: the agent's turn, two model calls, and one tool call. A million questions take about 8 GB in MongoDB, and 2 GB of its disk, compressed.

## What to look for

On the Load test page:

- **Questions a minute.** While *Answered* follows *Planned*, the app keeps up. When *Sent* falls below *Planned*, the load generator is waiting on too many open questions.
- **Answer time on the server.** The simulated model alone takes about 1.9 seconds. What is above that is the app's own time.
- **CPU.** The app process and its whole machine.
- **Spans written to MongoDB a second**, and **dropped**. The SDK writes in the background. When MongoDB can't keep up, its queue of 10,000 spans fills, and it drops spans rather than slow the answers down. The number of dropped spans is the first sign of the SDK's limit.

## Safety

- The dashboard on port 8000 is open to your IP address only, or to `ALLOWED_CIDR` if you set it. Nothing else is open to the internet.
- There is no SSH. The scripts use Systems Manager, through the IAM role of the machines.
- MongoDB has no password, and only the stack's own machines can reach it. Don't put real data in it.
- No API key goes to AWS: the model is simulated.
- The bucket blocks public access, and holds only the three programs.

## Settings

All optional, for the three scripts:

| Variable | Default | What it does |
|---|---|---|
| `AWS_PROFILE` | the default profile | The AWS CLI profile |
| `AWS_REGION` | `ap-south-1` | The region |
| `STACK` | `llmtrace-loadtest` | The stack's name, to run more than one |
| `ALLOWED_CIDR` | your IP address, `/32` | Who may open the dashboard |
| `APP_TYPE` | `c7g.2xlarge` | The machine under test |
| `MONGO_TYPE` | `m7g.xlarge` | The MongoDB machine |
| `DRIVER_TYPE` | `c7g.2xlarge` | The load generator's machine |

## When something goes wrong

- **The dashboard doesn't open.** Wait three minutes after `deploy.sh`. If your IP address has changed since, run `deploy.sh` again.
- **`deploy.sh` stops with a quota error.** Ask for more vCPUs under Service Quotas, or deploy smaller machines.
- **See a machine's log.** Its id is in the stack's outputs. For the chatbot:

  ```shell
  aws ssm send-command --instance-ids <AppInstance> --document-name AWS-RunShellScript \
    --parameters 'commands=["journalctl -u chatbot -n 50 --no-pager"]'
  ```

  Then read the output with `aws ssm get-command-invocation`. The load generator keeps each run's whole output in `/var/log/loadgen` on its machine.
