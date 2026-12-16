## 1. Tunnel creation and configuration

- [ ] 1.1 Determine whether `POST /accounts/{account}/cfd_tunnel` returns the connector token inline or only
  from `…/{id}/token` — verified by calling the create endpoint against a real Cloudflare account and
  inspecting the response for the connector token.
- [ ] 1.2 Confirm that a `config_src` of `cloudflare` makes `PUT …/{id}/configurations` the whole of the
  ingress, with no configuration file needed on the host — verified by setting the ingress through that
  endpoint on a real tunnel and confirming traffic routes with no host-side configuration file.

## 2. DNS and routing

- [ ] 2.1 Determine whether a proxied CNAME onto `<tunnel id>.cfargotunnel.com` is enough for a name to reach
  the connector, or whether an account-level hostname route is also needed — verified by creating only the
  CNAME against a real zone and testing whether the hostname reaches the connector.

## 3. Deletion and error handling

- [ ] 3.1 Determine what a delete answers for a tunnel that still has a connector attached — verified by
  deleting a real tunnel with an attached connector and recording the response.
- [ ] 3.2 Determine which of the account's own error codes mean "try again" as opposed to "this will never
  work" — verified by provoking each observed error code against the real account and classifying it.

## 4. Update the client

- [ ] 4.1 For each answer above, confirm the shape already assumed in `internal/hub/tunnel` or correct the
  client under it — verified by `go test -race -count=1 ./internal/hub/tunnel/...`.
