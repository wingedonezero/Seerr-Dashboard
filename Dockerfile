FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod main.go ./
COPY static/ static/
RUN CGO_ENABLED=0 go build -ldflags='-s -w' -o /seerr-dashboard .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /seerr-dashboard /seerr-dashboard
EXPOSE 8423
ENTRYPOINT ["/seerr-dashboard"]
