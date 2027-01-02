---
name: factory
description: >-
  Use when changing or describing how the Factory server takes, runs, checks or
  publishes a job. Gives the rules every job must keep and the claims to avoid.
version: 2.0.0
author: Anson Lee
license: MIT
metadata:
  hermes:
    tags: [factory, rest-api, jobs, persistence, pull-requests]
    related_skills: [documentation]
---

# Factory job rules

What works today is in the [server configuration](../../../docs/reference/server-config.md), [server storage](../../../docs/reference/server-storage.md) and [job API](../../../docs/reference/job-api.md). What is planned is in the [REST job contract](../../../docs/roadmap/rest-api-contract.md). Keep the two apart in every text.

## One way for every job

**request → durable admission → bounded execution → verification → provider PR create/update → inspectable outcome**

Every source of work, such as a ticket, an issue or a schedule, uses this way. Do not build a second one.

## Rules

- Admission is idempotent: the same key never makes a second job.
- History, resources and run time have limits.
- If the configured database is unavailable, stop. Never fall back to memory.
- Before you retry an uncertain write to a branch or a pull request, read the live state of the provider. Never create duplicates.
- Record the confirmed identity and URL of the pull request before you call a job successful.
- Keep the code repository provider and the issue tracker behind separate interfaces.
- Keep repositories, credentials, the harness and limits that the operator configured apart from data in a request.
- People decide unclear scope, merges, releases and deployments.

## Do not claim

- That memory storage is durable: its records are lost at a restart.
- That reconciliation runs the harness again or writes to the provider.
- That a pull request, a passed test or an agent's answer proves that the change is right.
- That a process, worktree, Nix shell or container alone is a security sandbox.
