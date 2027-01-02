# ☁️ AIM - Cloud Deployment Guide

> **Not ready.** The three scripts this page describes (`infrastructure/deployment/azure/deploy.sh`, `infrastructure/deployment/gcp/deploy.sh` and `infrastructure/deployment/aws/deploy.sh`) cannot bring a server up today: each stops at its image build after it has created a paid database and Redis, and the server would not accept the settings it hands over. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

This page records what each script is written to do on Azure, Google Cloud Platform (GCP) and Amazon Web Services (AWS), what a run creates before it stops, and what those resources cost.

Why a run stops:

- Each script builds its two images inside `apps/backend` and `apps/web`, and neither folder holds a Dockerfile: the two the repository has are `infrastructure/docker/Dockerfile.backend` and `infrastructure/docker/Dockerfile.frontend`. The script ends at that step, which comes after the steps that create the database and Redis.
- With an image in place the server would still refuse to start. The scripts hand it one database address in `DATABASE_URL`, which the server does not read: it requires `POSTGRES_HOST`, `POSTGRES_USER` and `POSTGRES_DB`. They do not hand over `KEYVAULT_MASTER_KEY` either.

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

The repository holds one deployment script for each of three cloud providers. None of them finishes today (see the note at the top of this page). The table names the service each script is written for and what a run creates, in order, before it stops:

| Cloud Provider | Service the script is written for | What a run creates before it stops |
|----------------|-----------------------------------|------------------------------------|
| **Azure** | Container Apps | Resource group, Container Registry, PostgreSQL Flexible Server, Azure Cache for Redis |
| **Google Cloud** | Cloud Run | Artifact Registry, Cloud SQL (PostgreSQL), Memorystore (Redis), VPC Access Connector |
| **AWS** | ECS Fargate | VPC with 4 subnets, ECR repositories, RDS PostgreSQL, ElastiCache Redis |

No run reaches the containers, so there is no time to a working deployment to give. The cost of the database and Redis starts when they exist: see [Cost Comparison](#-cost-comparison) for the estimates and each provider's Cleanup section for how to delete them.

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

> **Not ready.** `infrastructure/deployment/azure/deploy.sh` cannot bring a server up today: it stops at its image build after it has created a paid database and Redis, and the server would not accept the settings it hands over. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/azure/deploy.sh
```

### What Gets Deployed

A run today creates the resource group, the container registry, the PostgreSQL server and the Redis cache, in that order, and stops at the image build. The Container Apps environment and the two Container Apps are not created. The list is what the script is written to create:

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

The first command lists what a run has created, and it is the one to use after a run that stopped. The commands after it, and the Custom Domain section, need the two Container Apps, which no run creates today.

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

Run this after a run that stopped at the image build too: the registry, the PostgreSQL server and the Redis cache it created are billed until they are deleted.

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

> **Not ready.** `infrastructure/deployment/gcp/deploy.sh` cannot bring a server up today: it stops at its image build after it has created a paid database and Redis, and the server would not accept the settings it hands over. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/gcp/deploy.sh
```

### What Gets Deployed

A run today creates the Artifact Registry repository, the Cloud SQL instance, the Memorystore instance and the VPC Access Connector, in that order, and stops at the image build. The two Cloud Run services are not created. The list is what the script is written to create:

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

The commands in this section and in the Custom Domain section need the two Cloud Run services, which no run creates today.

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

After a run that stopped at the image build there are no Cloud Run services to delete, so skip the first two commands. The Cloud SQL instance, the Redis instance, the VPC connector and the Artifact Registry repository exist and are billed until they are deleted.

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

> **Not ready.** `infrastructure/deployment/aws/deploy.sh` cannot bring a server up today: it stops at its image build after it has created a paid database and Redis, and the server would not accept the settings it hands over. What works today is the [compose install from this repository](../docs/DEPLOYMENT.md#install-from-this-repository).

```bash
# Run deployment from the repository root
./infrastructure/deployment/aws/deploy.sh
```

### What Gets Deployed

A run today creates the VPC and its subnets, the two ECR repositories, the RDS instance and the ElastiCache cluster, in that order, and stops at the image build. The ECS cluster and the two ECS services are not created. The list is what the script is written to create:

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

The commands in this section, and the Application Load Balancer and Custom Domain sections, need the ECS cluster and its two services, which no run creates today.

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

After a run that stopped at the image build there are no ECS services and no ECS cluster to delete, so skip the first three commands. The RDS instance and the Redis cluster exist and are billed until they are deleted; the two ECR repositories and the VPC remain as well.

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

Each table prices everything its script is written to create, so each total is for a finished deployment, which no run reaches today. What a run that stops at the image build leaves behind, and bills, is the database row, the Redis row and the registry row of its table, with nothing serving requests. By these estimates the database and Redis come to about $36 a month on Azure, $45 on Google Cloud and $55 on AWS, before the registry and, on Google Cloud, the VPC Access Connector, which the table does not list. The two container rows of each table are not created.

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

The figures in this section are estimates for a finished deployment on each service. The scripts do not reach one today, so use them for planning only and measure your own.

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
