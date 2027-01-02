# ☁️ AIM - Cloud Deployment Guide

> **Not ready.** The three scripts this page describes (`infrastructure/deployment/azure/deploy.sh`, `infrastructure/deployment/gcp/deploy.sh` and `infrastructure/deployment/aws/deploy.sh`) cannot bring a server up. In each, the steps that create a paid database and a paid Redis stand before the step that builds the images; that step needs a Dockerfile that `apps/backend` and `apps/web` do not hold, so no run gets past it; and the server does not accept the settings the scripts hand over. A run that stops can leave paid resources behind. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

This page records what each script is written to do on Azure, Google Cloud Platform (GCP) and Amazon Web Services (AWS), the order of its steps, and what the resources it names cost. It is written from the text of the scripts, not from a run of them.

Why the scripts are not ready:

- Each script takes these steps in this order: registry, database, Redis, on Google Cloud a network connector, then the images. So the steps that create a paid database and a paid Redis stand before the step that builds the images.
- The image step builds inside `apps/backend` and `apps/web` and needs a Dockerfile there. Neither folder holds one: the two the repository has are `infrastructure/docker/Dockerfile.backend` and `infrastructure/docker/Dockerfile.frontend`. The AWS and Azure scripts name the file (`-f Dockerfile`); the Google Cloud script expects it in the folder. So no run gets past that step.
- The server does not accept the settings the scripts hand over. They hand it one database address in `DATABASE_URL`, which the server never reads: it requires `POSTGRES_HOST`, `POSTGRES_USER` and `POSTGRES_DB`. They do not hand over `KEYVAULT_MASTER_KEY` either.
- A run that stops can leave paid resources behind. Which ones depends on how far the run got, and a run may stop before the image step. After any run, look at what exists in your account and delete it (see each provider's Cleanup section).
- Running a script again can add to the bill. Some default names carry the time of the run (`SQL_INSTANCE` on Google Cloud, `ACR_NAME` and `POSTGRES_SERVER` on Azure), so with the default names a second run makes a second database on Google Cloud, and a second registry and a second database on Azure. The AWS script has no such name.

---

## 📋 Table of Contents

1. [Overview](#overview)
2. [Azure Deployment](#-azure-deployment)
3. [Google Cloud Deployment](#-google-cloud-deployment)
4. [AWS Deployment](#-aws-deployment)
5. [Cost Comparison](#-cost-comparison)
6. [Performance Comparison](#-performance-comparison)

---

## Overview

The repository holds one deployment script for each of three cloud providers. None of them is ready (see the note at the top of this page). The table names the service each script is written for and what the steps that stand before its image step are written to create, in order:

| Cloud Provider | Service the script is written for | What the steps before the image step are written to create |
|----------------|-----------------------------------|------------------------------------------------------------|
| **Azure** | Container Apps | Resource group, Container Registry, PostgreSQL Flexible Server, Azure Cache for Redis |
| **Google Cloud** | Cloud Run | Artifact Registry, Cloud SQL (PostgreSQL), Memorystore (Redis), VPC Access Connector |
| **AWS** | ECS Fargate | VPC with 4 subnets, ECR repositories, RDS PostgreSQL, ElastiCache Redis |

No run gets past the image step, and the containers stand after it, so there is no time to a working deployment to give. A database and a Redis are billed from the moment they exist: see [Cost Comparison](#-cost-comparison) for the estimates and each provider's Cleanup section for how to find and delete what a run left behind.

## Docker Image Tags

Each `aim-server` and `aim-dashboard` image carries four tags, written by a push of the matching `platform-vX.Y.Z` tag and by nothing else (not a merge to `main`, not a manual run). With 1.0.0 as the example:

| Tag | Description |
|-----|-------------|
| `1.0.0` | One platform release. Never changes once published |
| `1.0` | The newest release in the 1.0 line; fixes ship forward only, as a new patch release |
| `1` | The newest release in the 1 line; fixes ship forward only |
| `latest` | The newest platform release |

The `edge` tag is retired: it is frozen at the last build of `main` published before merges stopped publishing and will be removed. Use `latest`, a digest, or a build from source instead.

All images are signed with [cosign](https://github.com/sigstore/cosign) (keyless, OIDC-based). To verify:

```bash
cosign verify --certificate-identity-regexp=".*opena2a-org.*" --certificate-oidc-issuer="https://token.actions.githubusercontent.com" ghcr.io/opena2a-org/aim-server:latest
```

---

## 🔵 Azure Deployment

### Prerequisites

```bash
# Install Azure CLI
# macOS
brew install azure-cli

# Linux
curl -sL https://aka.ms/InstallAzureCLIDeb | sudo bash

# Windows
# Download from https://aka.ms/installazurecliwindows

# Login to Azure
az login
```

### Quick Deploy

```bash
# Set environment variables (optional)
export AIM_RESOURCE_GROUP="aim-production"
export AIM_LOCATION="eastus"
```

> **Not ready.** `infrastructure/deployment/azure/deploy.sh` cannot bring a server up. Its steps that create a paid database and a paid Redis stand before the step that builds the images; that step needs a Dockerfile that `apps/backend` and `apps/web` do not hold, so no run gets past it; and the server does not accept the settings the script hands over. A run that stops can leave paid resources behind. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/azure/deploy.sh
```

### What Gets Deployed

The script takes its steps in this order: the resource group, the container registry, the PostgreSQL server, the Redis cache, the images, then the Container Apps environment and the two Container Apps. No run gets past the image step, so the steps for the Container Apps environment and the two Container Apps are never reached. The list is what the script is written to create:

- **Container Apps Environment**: Managed Kubernetes environment
- **Azure Container Registry (ACR)**: Private Docker registry
- **PostgreSQL Flexible Server**: Managed database (32GB storage)
- **Azure Cache for Redis**: In-memory cache
- **2 Container Apps**:
  - Backend (Go/Fiber) - 1 vCPU, 2GB RAM
  - Frontend (Next.js) - 0.5 vCPU, 1GB RAM

### Configuration Options

```bash
# Resource Group
export AIM_RESOURCE_GROUP="aim-prod"

# Azure Region (eastus, westus2, centralus, etc.)
export AIM_LOCATION="eastus"

# Container App Environment Name
export AIM_CONTAINER_APP_ENV="aim-environment"

# Container Registry Name (must be globally unique)
export AIM_ACR_NAME="aimregistry123456"

# PostgreSQL Server Name
export AIM_POSTGRES_SERVER="aim-postgres-123456"

# Redis Cache Name
export AIM_REDIS_NAME="aim-redis"
```

### Post-Deployment

The first command lists what exists in the resource group, and it is the one to use after a run that stopped. The commands after it, and the Custom Domain section, need the two Container Apps, whose steps stand after the image step, which no run gets past.

```bash
# View deployed resources
az resource list --resource-group $AIM_RESOURCE_GROUP --output table

# View backend logs
az containerapp logs show --name aim-backend --resource-group $AIM_RESOURCE_GROUP

# Scale backend
az containerapp update \
  --name aim-backend \
  --resource-group $AIM_RESOURCE_GROUP \
  --min-replicas 2 \
  --max-replicas 10

# Update backend image
az containerapp update \
  --name aim-backend \
  --resource-group $AIM_RESOURCE_GROUP \
  --image $ACR_NAME.azurecr.io/aim-backend:latest
```

### Custom Domain (Optional)

```bash
# Add custom domain
az containerapp hostname add \
  --name aim-frontend \
  --resource-group $AIM_RESOURCE_GROUP \
  --hostname yourdomain.com

# Bind SSL certificate
az containerapp hostname bind \
  --name aim-frontend \
  --resource-group $AIM_RESOURCE_GROUP \
  --hostname yourdomain.com \
  --certificate-identity /subscriptions/.../certificates/your-cert
```

### Cleanup

After a run that stopped, look at what exists before you delete: the first command under Post-Deployment lists what the resource group holds. A registry, a PostgreSQL server or a Redis cache that exists is billed until it is deleted. With the default names a second run makes a second registry and a second PostgreSQL server, because both names carry the time of the run, so the list can hold more than one of each. The command below deletes the resource group and everything in it: use it only when the group holds nothing you want to keep.

```bash
# Delete all resources
az group delete --name $AIM_RESOURCE_GROUP --yes
```

---

## 🟢 Google Cloud Deployment

### Prerequisites

```bash
# Install gcloud CLI
# macOS
brew install --cask google-cloud-sdk

# Linux
curl https://sdk.cloud.google.com | bash

# Windows
# Download from https://cloud.google.com/sdk/docs/install

# Login to GCP
gcloud auth login

# Set project
gcloud config set project YOUR_PROJECT_ID
```

### Quick Deploy

```bash
# Set environment variables (optional)
export GCP_PROJECT_ID="your-project-id"
export GCP_REGION="us-central1"
```

> **Not ready.** `infrastructure/deployment/gcp/deploy.sh` cannot bring a server up. Its steps that create a paid database and a paid Redis stand before the step that builds the images; that step needs a Dockerfile that `apps/backend` and `apps/web` do not hold, so no run gets past it; and the server does not accept the settings the script hands over. A run that stops can leave paid resources behind. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/gcp/deploy.sh
```

### What Gets Deployed

The script takes its steps in this order: the Artifact Registry repository, the Cloud SQL instance, the Memorystore instance, the VPC Access Connector, the images, then the two Cloud Run services. No run gets past the image step, so the steps for the two Cloud Run services are never reached. The list is what the script is written to create:

- **Cloud Run Services**: Serverless containers
- **Artifact Registry**: Private Docker registry
- **Cloud SQL (PostgreSQL)**: Managed database
- **Memorystore (Redis)**: In-memory cache
- **VPC Access Connector**: Private networking
- **2 Cloud Run Services**:
  - Backend - 1 vCPU, 2GB RAM
  - Frontend - 1 vCPU, 1GB RAM

### Configuration Options

```bash
# Project ID
export GCP_PROJECT_ID="your-project-id"

# Region (us-central1, us-east1, europe-west1, etc.)
export GCP_REGION="us-central1"

# Service Name
export AIM_SERVICE_NAME="aim"

# Cloud SQL Instance Name
export AIM_SQL_INSTANCE="aim-postgres-123456"

# Redis Instance Name
export AIM_REDIS_INSTANCE="aim-redis"

# VPC Connector Name
export AIM_VPC_CONNECTOR="aim-vpc-connector"
```

### Post-Deployment

The commands in this section and in the Custom Domain section need the two Cloud Run services, whose steps stand after the image step, which no run gets past.

```bash
# View deployed services
gcloud run services list --region $GCP_REGION

# View backend logs
gcloud run services logs read aim-backend --region $GCP_REGION --limit 100

# Scale backend
gcloud run services update aim-backend \
  --region $GCP_REGION \
  --min-instances 2 \
  --max-instances 10

# Update backend image
gcloud run deploy aim-backend \
  --image ${GCP_REGION}-docker.pkg.dev/${GCP_PROJECT_ID}/aim-docker/aim-backend:latest \
  --region $GCP_REGION
```

### Custom Domain (Optional)

```bash
# Map custom domain
gcloud run domain-mappings create \
  --service aim-frontend \
  --domain yourdomain.com \
  --region $GCP_REGION

# Verify domain ownership in Google Search Console
# https://search.google.com/search-console
```

### Cleanup

After a run that stopped, look at what exists in the project and delete that: none of the resources below is sure to be there, so run only the delete commands for what you find. A Cloud SQL instance, a Redis instance or a VPC connector that exists is billed until it is deleted. With the default names the name of the Cloud SQL instance carries the time of the run, so a second run makes a second instance, and `$AIM_SQL_INSTANCE` is empty unless you set it: `gcloud sql instances list` shows each instance by name, and each is deleted by its name.

```bash
# Delete Cloud Run services
gcloud run services delete aim-backend --region $GCP_REGION --quiet
gcloud run services delete aim-frontend --region $GCP_REGION --quiet

# Delete Cloud SQL instance
gcloud sql instances delete $AIM_SQL_INSTANCE --quiet

# Delete Redis instance
gcloud redis instances delete $AIM_REDIS_INSTANCE --region $GCP_REGION --quiet

# Delete VPC connector
gcloud compute networks vpc-access connectors delete $AIM_VPC_CONNECTOR --region $GCP_REGION --quiet

# Delete Artifact Registry
gcloud artifacts repositories delete aim-docker --location $GCP_REGION --quiet
```

---

## 🟠 AWS Deployment

### Prerequisites

```bash
# Install AWS CLI
# macOS
brew install awscli

# Linux
curl "https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip" -o "awscliv2.zip"
unzip awscliv2.zip
sudo ./aws/install

# Windows
# Download from https://aws.amazon.com/cli/

# Configure AWS credentials
aws configure

# Install jq (required for JSON parsing)
# macOS
brew install jq

# Linux
sudo apt-get install jq
```

### Quick Deploy

```bash
# Set environment variables (optional)
export AWS_REGION="us-east-1"
```

> **Not ready.** `infrastructure/deployment/aws/deploy.sh` cannot bring a server up. Its steps that create a paid database and a paid Redis stand before the step that builds the images; that step needs a Dockerfile that `apps/backend` and `apps/web` do not hold, so no run gets past it; and the server does not accept the settings the script hands over. A run that stops can leave paid resources behind. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/aws/deploy.sh
```

### What Gets Deployed

The script takes its steps in this order: the VPC and its subnets, the two ECR repositories, the RDS instance, the ElastiCache cluster, the images, then the ECS cluster and the two ECS services. No run gets past the image step, so the steps for the ECS cluster and the two ECS services are never reached. The list is what the script is written to create:

- **ECS Fargate Cluster**: Serverless containers
- **ECR Repositories**: Private Docker registries
- **RDS PostgreSQL**: Managed database (20GB storage)
- **ElastiCache Redis**: In-memory cache
- **VPC**: Isolated network (4 subnets across 2 AZs)
- **2 ECS Services**:
  - Backend - 1 vCPU, 2GB RAM
  - Frontend - 0.5 vCPU, 1GB RAM

### Configuration Options

```bash
# AWS Region
export AWS_REGION="us-east-1"

# ECS Cluster Name
export AIM_CLUSTER="aim-cluster"

# Service Name
export AIM_SERVICE="aim"

# ECR Repository Names
export AIM_ECR_BACKEND="aim-backend"
export AIM_ECR_FRONTEND="aim-frontend"

# RDS Instance Identifier
export AIM_RDS_INSTANCE="aim-postgres"

# Redis Cluster ID
export AIM_REDIS="aim-redis"

# VPC Name
export AIM_VPC="aim-vpc"
```

### Post-Deployment

The commands in this section, and the Application Load Balancer and Custom Domain sections, need the ECS cluster and its two services, whose steps stand after the image step, which no run gets past.

```bash
# View ECS services
aws ecs list-services --cluster $AIM_CLUSTER

# View backend logs
aws logs tail /ecs/aim-backend --follow

# Scale backend
aws ecs update-service \
  --cluster $AIM_CLUSTER \
  --service aim-backend \
  --desired-count 2

# Update backend (force new deployment)
aws ecs update-service \
  --cluster $AIM_CLUSTER \
  --service aim-backend \
  --force-new-deployment
```

### Application Load Balancer (Recommended)

For production, add an Application Load Balancer (ALB):

```bash
# Create ALB
aws elbv2 create-load-balancer \
  --name aim-alb \
  --subnets subnet-xxx subnet-yyy \
  --security-groups sg-xxx

# Create target group
aws elbv2 create-target-group \
  --name aim-backend-tg \
  --protocol HTTP \
  --port 8080 \
  --vpc-id vpc-xxx \
  --target-type ip

# Update ECS service to use ALB
aws ecs update-service \
  --cluster $AIM_CLUSTER \
  --service aim-backend \
  --load-balancers targetGroupArn=arn:aws:elasticloadbalancing:...
```

### Custom Domain (Optional)

```bash
# Create Route53 hosted zone (if needed)
aws route53 create-hosted-zone --name yourdomain.com

# Create A record pointing to ALB
aws route53 change-resource-record-sets \
  --hosted-zone-id Z1234567890ABC \
  --change-batch file://route53-change.json
```

### Cleanup

After a run that stopped, look at what exists in the account and region and delete that: none of the resources below is sure to be there, so run only the delete commands for what you find. An RDS instance or a Redis cluster that exists is billed until it is deleted. The commands below do not delete the two ECR repositories or the VPC: look for those as well. The AWS script has no default name that carries the time of the run.

```bash
# Delete ECS services
aws ecs delete-service --cluster $AIM_CLUSTER --service aim-backend --force
aws ecs delete-service --cluster $AIM_CLUSTER --service aim-frontend --force

# Delete ECS cluster
aws ecs delete-cluster --cluster $AIM_CLUSTER

# Delete RDS instance
aws rds delete-db-instance \
  --db-instance-identifier $AIM_RDS_INSTANCE \
  --skip-final-snapshot

# Delete Redis cluster
aws elasticache delete-cache-cluster --cache-cluster-id $AIM_REDIS

# Delete VPC (requires deleting all resources first)
# This is complex - consider using the AWS console
```

---

## 💰 Cost Comparison

### Monthly Costs (Estimated)

Each table prices everything its script is written to create, so each total is for a finished deployment, which no run reaches today. A run that stops can leave a database, a Redis and a registry behind with nothing serving requests, and each is billed while it exists. By these estimates a database and a Redis together come to about $36 a month on Azure, $45 on Google Cloud and $55 on AWS, before the registry and, on Google Cloud, the VPC Access Connector, which the table does not list. With the default names a second run makes a second database on Google Cloud, and a second registry and a second database on Azure, and each is billed as well. The steps for the two container rows of each table stand after the image step, which no run gets past.

#### Azure Container Apps

| Resource | Configuration | Monthly Cost |
|----------|---------------|--------------|
| Backend Container App | 1 vCPU, 2GB RAM | ~$30 |
| Frontend Container App | 0.5 vCPU, 1GB RAM | ~$15 |
| PostgreSQL Flexible | Burstable, 32GB | ~$20 |
| Redis Cache | Basic, C0 | ~$16 |
| Container Registry | Basic | ~$5 |
| **Total** | | **~$86/month** |

#### Google Cloud Run

| Resource | Configuration | Monthly Cost |
|----------|---------------|--------------|
| Backend Cloud Run | 1 vCPU, 2GB RAM | ~$25 |
| Frontend Cloud Run | 1 vCPU, 1GB RAM | ~$12 |
| Cloud SQL (PostgreSQL) | db-f1-micro | ~$25 |
| Memorystore (Redis) | Basic, 1GB | ~$20 |
| Artifact Registry | | ~$0.10/GB |
| **Total** | | **~$82/month** |

#### AWS ECS Fargate

| Resource | Configuration | Monthly Cost |
|----------|---------------|--------------|
| Backend ECS Task | 1 vCPU, 2GB RAM | ~$35 |
| Frontend ECS Task | 0.5 vCPU, 1GB RAM | ~$18 |
| RDS PostgreSQL | db.t3.micro | ~$30 |
| ElastiCache Redis | cache.t3.micro | ~$25 |
| ECR Storage | | ~$1/GB |
| Data Transfer | | ~$10 |
| **Total** | | **~$119/month** |

**Note**: Costs vary based on region, usage, and data transfer. Always use official cloud pricing calculators.

---

## ⚡ Performance Comparison

The figures in this section are estimates for a finished deployment on each service. No run of the scripts gets to one today, so use them for planning only and measure your own.

### Cold Start Times

| Provider | Cold Start | Warm Start |
|----------|------------|------------|
| **Azure Container Apps** | 2-3 seconds | <100ms |
| **Google Cloud Run** | 1-2 seconds | <100ms |
| **AWS ECS Fargate** | 30-60 seconds | <100ms |

### Throughput (Requests/Second)

| Provider | Single Instance | Auto-Scaled (10 instances) |
|----------|-----------------|----------------------------|
| **Azure Container Apps** | ~500 req/s | ~5,000 req/s |
| **Google Cloud Run** | ~600 req/s | ~6,000 req/s |
| **AWS ECS Fargate** | ~400 req/s | ~4,000 req/s |

### Latency (p95)

| Provider | Database Query | API Response |
|----------|----------------|--------------|
| **Azure Container Apps** | 15-20ms | 50-80ms |
| **Google Cloud Run** | 10-15ms | 40-70ms |
| **AWS ECS Fargate** | 20-25ms | 60-90ms |

---

## 🎯 Recommendations

These points compare the three cloud services. They do not make any of the three scripts ready: what works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

### Choose **Azure** if:
- ✅ You need auto-scaling
- ✅ You're already using Microsoft services
- ✅ You want integrated monitoring with Application Insights

### Choose **GCP** if:
- ✅ You want the fastest cold starts
- ✅ You need best-in-class serverless experience
- ✅ You want pay-per-use pricing (can be cheaper at low scale)

### Choose **AWS** if:
- ✅ You're already invested in AWS ecosystem
- ✅ You need maximum control and customization
- ✅ You want the most mature container orchestration

---

## 🔒 Security Checklist

Before going to production on any cloud:

- [ ] Enable HTTPS/TLS with managed certificates
- [ ] Enable database encryption at rest
- [ ] Set up VPC/Private networking
- [ ] Configure firewall rules (allow only necessary ports)
- [ ] Enable audit logging
- [ ] Set up CloudWatch/Cloud Monitoring alerts
- [ ] Rotate secrets regularly
- [ ] Enable DDoS protection
- [ ] Set up WAF (Web Application Firewall)
- [ ] Configure backup retention policies
- [ ] Enable multi-factor authentication
- [ ] Review IAM permissions (principle of least privilege)

---

## 📞 Support

- **Documentation**: https://opena2a.org/docs
- **GitHub Issues**: https://github.com/opena2a-org/agent-identity-management/issues
- **Discord**: https://discord.gg/opena2a
- **Email**: info@opena2a.org

---

**🛡️ Happy Cloud Deploying with AIM!**
