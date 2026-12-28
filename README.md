# DataDack Go SDK

The Go client of the [DataDack Cloud](https://datadack.cloud) API. It signs in,
renews its token, repeats requests where that is safe, waits until a resource
is ready and turns refusals into typed errors. The DataDack Terraform provider
is built on it.

```go
key, err := datadack.NewAccessKey(os.Getenv("DATADACK_ACCESS_KEY"))
// handle err
client, err := datadack.New(datadack.Config{Credential: key})
// handle err
vpc, err := client.VPCs.Create(ctx, datadack.VPCCreate{
	Name: "shop", CIDR: "10.0.0.0/16", Region: "ap-south-3",
})
// handle err
vpc, err = client.VPCs.WaitAvailable(ctx, vpc.ID)
```

It covers availability zones, VPCs, subnets, and security groups with their
rules. `Client.Do` reaches any other route.

## Good to know

- **A lost answer is safe.** Creates carry an `Idempotency-Key`, so repeating
  one after a dropped connection does not make a second resource.
- **`IsNotFound` checks more than the status.** Some routes also answer 404 when
  reading failed. Never treat a bare 404 as a deletion.
- **`IsUnsure`** says that a failed write may have taken effect.
- **Deleting a VPC deletes what is in it.** `VPCs.Contents` lists that first.

## Testing your own code

`datadacktest` is a DataDack API in memory. It costs nothing and creates
nothing real:

```go
api := datadacktest.New(t)
client, _ := datadack.New(datadack.Config{Credential: key, Endpoint: api.URL})
```

It can lose answers, refuse requests and change things behind your back.

## Versions

This is 0.x: names may still change between minor versions. The
[changelog](CHANGELOG.md) says when they do.

Licensed under [Apache 2.0](LICENSE).
