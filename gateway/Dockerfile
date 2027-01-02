FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go presets.json ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /gateway .

FROM gcr.io/distroless/static-debian12
COPY --from=build /gateway /gateway
EXPOSE 8080
ENTRYPOINT ["/gateway"]
