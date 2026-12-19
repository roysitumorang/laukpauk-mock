FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /laukpauk-mock .

FROM alpine:3.21
RUN adduser -D -H mock && mkdir /data && chown mock /data
USER mock
# the state file (MOCK_DATA_FILE) lives in /data
WORKDIR /data
COPY --from=build /laukpauk-mock /usr/local/bin/laukpauk-mock
EXPOSE 8090
ENTRYPOINT ["laukpauk-mock"]
