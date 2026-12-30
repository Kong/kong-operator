FROM busybox:1.38.0@sha256:99b2ea28f690f4bdb19c1d802f51f0d138af0c3b098f08e205c448d05dd56dc5 AS builder

RUN mkdir myheader &&\
    dd if=/dev/urandom of=/myheader/handler.lua bs=512k count=1 &&\
    dd if=/dev/urandom of=/myheader/schema.lua bs=512k count=1


FROM scratch

COPY --from=builder /myheader /
