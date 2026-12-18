// The dashboard is not Go code. This file keeps frontend/ (including npm packages that ship Go files) out of the main module, so go build, vet, test, and staticcheck on ./... skip it.
module factory.invalid/frontend
