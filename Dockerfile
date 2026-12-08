FROM golang:1.25-alpine AS build
WORKDIR /s
COPY go.mod main.go index.html ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /quizbox

FROM scratch
COPY --from=build /quizbox /quizbox
# ADDR=:8080 para escuchar dentro de la red de Docker (fuera de Docker el
# binario solo escucha en 127.0.0.1). Límites del runtime para gastar poca RAM.
ENV DATA_DIR=/data ADDR=:8080 GOGC=50 GOMEMLIMIT=40MiB GOMAXPROCS=2
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s --start-period=5s --retries=3 CMD ["/quizbox", "-healthcheck"]
ENTRYPOINT ["/quizbox"]
