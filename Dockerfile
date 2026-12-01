FROM golang:1.26.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api/ api/
COPY internal/ internal/
COPY cmd/ cmd/
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/notes ./cmd/mailer

FROM scratch AS notes
COPY --from=build /out/notes /notes
USER 65532:65532
ENTRYPOINT ["/notes"]

FROM scratch AS mailer
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/mailer /mailer
USER 65532:65532
ENTRYPOINT ["/mailer"]
