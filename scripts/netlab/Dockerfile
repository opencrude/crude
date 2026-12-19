# One image for every network-lab role: client, router, server and provider.
# BASE is the verified, imported official Ubuntu base tarball (see netlab.py);
# no registry pull is involved. Each server generates its own TLS leaf at provisioning.
ARG BASE
FROM ${BASE}
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8 LC_ALL=C.UTF-8
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      openssl tmux iproute2 iptables conntrack ethtool \
      iputils-ping tcpdump python3 procps git ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --uid 1000 --shell /bin/bash crude \
 && ln -s /opt/crude/crude /usr/local/bin/crude
