build:
	@ go build -o restreamer -ldflags="-s -w" cmd/restreamer/main.go

lint:
	@ ~/go/bin/golangci-lint run --fix --deadline=10s

snapshot:
	@ goreleaser release --snapshot --clean

tag:
	@ git tag -f -a ${TAG} -m ${TAG}
	@ git push -f origin ${TAG}
