# Build stage
FROM golang:1.27-alpine AS builder
WORKDIR /app
RUN apk add --no-cache curl make
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN TAILWIND_ASSET=tailwindcss-linux-x64-musl make build

# Runtime stage
FROM gcr.io/distroless/static-debian13:nonroot
WORKDIR /
COPY --from=builder /app/bin/tabula /tabula
EXPOSE 8080
ENTRYPOINT ["/tabula"]
