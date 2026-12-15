FROM busybox:1.38.0@sha256:99b2ea28f690f4bdb19c1d802f51f0d138af0c3b098f08e205c448d05dd56dc5 AS builder

COPY myheader/schema.lua /myheader/
RUN dd if=/dev/urandom of=/myheader/handler.lua bs=1M count=2


FROM scratch

COPY --from=builder /myheader /
