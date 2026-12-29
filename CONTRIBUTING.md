# Contributing

Bug reports, address formats of your country and pull requests are welcome.

## Run it

`scripts/quickstart.sh` starts everything on a small country, with a test page that shows how each
suggestion got its points. After a change in the Go service:

```bash
docker compose up -d --build --no-deps placesonar
```

## Check it

```bash
scripts/check.sh        # everything, 1 to 3 minutes; or one part: go, deploy, photon, widget
```

It only needs Docker, bash and python3. GitHub runs the same command on each pull request.

## Change the ranking

- Every rule is in `placesonar/internal/scoring`, with its weight in `scoring.go`.
- The quality check replays real French addresses. When it fails, some suggestions got worse; when they
  get better, raise the expected figures in `placesonar/internal/server/quality_test.go`.
- Bump `algoVersion` in `version.go` when the same weights give another result: it empties the cache.
- A change in what is asked to Photon or Addok needs a new recording, on the whole of France: the
  command is at the top of `quality_test.go`.

## Report a wrong suggestion

Give what was typed, the country, what you expected and what you got. The *JSON of the answer* section of
the test page has all the details. If the address is wrong in
[OpenStreetMap](https://www.openstreetmap.org/) itself, fix it there: everyone benefits, and it comes back
here with the next update of the index.

Do not post the address of a private person in a public issue.
