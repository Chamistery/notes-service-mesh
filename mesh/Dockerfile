FROM alpine:3.23
RUN apk add --no-cache openssl python3
WORKDIR /mesh
COPY generate.py topology.json *.conf.tmpl ./
ENTRYPOINT ["python3", "/mesh/generate.py"]
