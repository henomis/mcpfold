# The mcpocus proxy command. Build: docker build -t mcpocus .
# A stdio upstream runs inside the container: build FROM an image that has its command.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.released=${VERSION}" -o /mcpocus ./cmd/mcpocus

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mcpocus /usr/local/bin/mcpocus
EXPOSE 8080
ENTRYPOINT ["mcpocus"]
