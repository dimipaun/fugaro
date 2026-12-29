# SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
# See ee/LICENSE for the terms.
#
# The identity service's image (mobile identity plan task A1): the program alone
# in a distroless static image, for the signer's Cloud Run service (A3).
#
# It is the process that turns one verified sign-in into one project-bound
# assertion, and it keeps each person's sealed paired list. It holds the Cloud KMS
# client and the list's database client: no secret and nothing mounted into it. What it reads that is not its own is
# Google's published Firebase key set (public, fetched over HTTPS) and the
# served, root-signed key set — a document of public keys, which the owner writes
# and this service reads.
#
# **The grants the deploy gives it**, none of which this file can express: the
# container's own service account may sign with, and read the public half of, the
# signing ring's keys; seal and open with the paired list's key; read and write
# the list's database; and read the served key set's bucket (../../terraform). The route is public, because the phones that call it
# hold no Google identity — what admits a caller is the Firebase ID token in the
# request and nothing else, which is why this service's own account is the only
# credential in the container.
#
# Cloud Run sets no command and no args, so the entrypoint below is what a
# revision runs. The program reads the variables main.go names and no others,
# which ../../terraform/main.tf sets, and it refuses
# every other FUGARO_ variable, which is how another service's environment cannot
# end up in this process by a mistake in a deploy script (main.go's loadConfig).
#
# **This file's first two lines are the ee/ notice**, so there is no
# `# syntax=` directive and this Dockerfile uses no BuildKit-only instruction
# (see the minter's Dockerfile beside it, in ee/keyservice/cmd/minter).
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY ee ./ee
COPY internal ./internal
COPY images ./images
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w" -o /out/identitysvc ./ee/identitysvc/cmd/identitysvc

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/identitysvc /usr/local/bin/identitysvc
USER 65532:65532
LABEL org.opencontainers.image.licenses="LicenseRef-Fugaro-Subscription"
ENTRYPOINT ["/usr/local/bin/identitysvc"]
