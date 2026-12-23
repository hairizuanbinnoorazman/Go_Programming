FROM golang:1.26-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOWORK=off
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go build -trimpath -ldflags="-s -w" -o /food-discovery .

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /food-discovery /app/food-discovery
COPY template.html sources.json restaurants.json seasonal.json evidence.json seed.json menu-sources.json openings.json fast-food-sources.json event-sources.json events.json discovery-sources.json rating-sources.json ./
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/app/food-discovery"]
CMD ["serve"]
