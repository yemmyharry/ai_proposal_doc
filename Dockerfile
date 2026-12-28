FROM node:22-alpine AS web
WORKDIR /web
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS api
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && adduser -D app
COPY --from=api /server /server
COPY --from=web /web/dist /static
ENV STATIC_DIR=/static
USER app
CMD ["/server"]
