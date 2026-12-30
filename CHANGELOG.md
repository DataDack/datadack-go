# Changelog

## 0.8.0 - 2026-12-30

- `Apps`: web apps from GitHub repositories, and hostnames of your own domains
  for them.
- `Domains.ImportCertificate` and the other calls for TLS certificates.

## 0.7.0 - 2026-12-30

- `APIs`: the API gateway, with integrations, routes, authorizers, stages,
  deployments, API keys and usage plans.

## 0.6.0 - 2026-12-30

- `Functions`: serverless functions made of files, their addresses and their
  schedules. `Create` refuses a name that is taken, which the API does not.

## 0.5.0 - 2026-12-30

- `IAM`: users, groups, roles, policies and access keys. What is created there is
  sent once, because the API does not recognise a repeated request.
- `Alerts`: alarms and the channels they are sent to.

## 0.4.0 - 2026-12-30

- `Snapshots` of VMs with their schedules, and `Domains`.
- `IsNotFound` knows how the API words a missing domain or snapshot schedule.

## 0.3.0 - 2026-12-30

- `NATGateways`, `RouteTables` and `VPNs` with their users, connections and
  customer gateways.
- `NetworkACLs`, `IPSets`, `NetworkInterfaces` and `Peerings`.
- `datadacktest` has all of these.

## 0.2.1 - 2026-12-30

- `datadacktest`: a launch template without a boot disk size gets 10 GB, as the
  API gives it.

## 0.2.0 - 2026-12-30

- `LaunchTemplates`, `AutoScaling` with its scaling policies and schedules, and
  replacing a group's VMs with `StartRefresh`.
- `LoadBalancers` with their listeners and rules, and `TargetGroups`.
- `datadacktest` has all of these. An auto scaling group there launches VMs by
  itself, and they have its `asg_id`.

## 0.1.1 - 2026-12-29

- The rule that a VM stays until its billing month ends is for monthly VMs, not
  hourly ones. An hourly VM can be deleted at any time.
- `IsInBillingMonth`, `VMs.ScheduleDeletion`, `VMs.CancelDeletion`,
  `VM.MonthlyTerm` and `VM.DeleteAt`.
- `datadacktest`: `HoldMonthlyVMs` makes the fake refuse to delete monthly VMs.

## 0.1.0 - 2026-12-29

The first version.

- Sign-in with an access key or a signing key, safe retries,
  waiting, availability zones, VPCs, subnets, security groups and their rules.
- `datadacktest`, a DataDack API in memory for tests.
- SSH keys, static IPs, disks, VMs, machine types and images.
- Hourly billing for VMs, `VMs.SetBillingCycle` and `Client.BillingCycle`.
- `IsConflict`.
- `OpenProfile` uses a sign-in that the DataDack CLI keeps.
- A write that is not safe to repeat no longer carries an `Idempotency-Key`. Go's
  HTTP client repeats such a request by itself when the connection drops.
