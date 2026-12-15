FROM busybox:1.38.0@sha256:99b2ea28f690f4bdb19c1d802f51f0d138af0c3b098f08e205c448d05dd56dc5 AS builder

COPY myheader /myheader/
RUN sed -i 's/"myheader"/"newheader"/g' /myheader/**
RUN sed -i 's/"roar"/"amazing"/g' /myheader/**


FROM scratch

COPY --from=builder /myheader /
