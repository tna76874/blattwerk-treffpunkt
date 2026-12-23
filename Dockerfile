FROM golang:1.26-alpine AS bau
WORKDIR /quelle
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /treffpunkt ./programm/server && mkdir /daten

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=bau /treffpunkt /treffpunkt
# Der Ordner gehört dem Benutzer ohne Rechte, ein neues Docker-Volume übernimmt das.
COPY --from=bau --chown=nonroot:nonroot /daten /daten
ENV TREFF_ORDNER=/daten TREFF_LAUSCHE=:8080
VOLUME /daten
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD ["/treffpunkt", "gesund"]
ENTRYPOINT ["/treffpunkt"]
