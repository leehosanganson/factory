# A sandbox image with Go and Python for agents and verification checks.
# Build the base first (make sandbox-agent-image, which make up SANDBOX=on also
# runs), then:
#   docker build --tag factory-sandbox-go:local examples/sandbox-image
#   make up SANDBOX=on SANDBOX_IMAGE=factory-sandbox-go:local
# The sandbox's root filesystem is read-only and HOME is under /work, so Go's
# module and build caches land in the writable /work tmpfs.
FROM factory-sandbox-agent:local
USER root
RUN apk add --no-cache go python3
USER 65532:65532
