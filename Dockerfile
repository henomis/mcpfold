# The mcpfold proxy command. Build: docker build -t mcpfold .
# A stdio upstream runs inside the container: build FROM an image that has its command.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.released=${VERSION}" -o /mcpfold ./cmd/mcpfold

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mcpfold /usr/local/bin/mcpfold
EXPOSE 8080
ENTRYPOINT ["mcpfold"]
