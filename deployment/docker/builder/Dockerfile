FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS go_builder

FROM go_builder
STOPSIGNAL SIGINT
RUN apt update && apt install -y \
    gcc-x86-64-linux-gnu \
    gcc-aarch64-linux-gnu
