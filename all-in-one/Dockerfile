ARG HUB=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress
ARG BASE_VERSION=2022-10-27T19-02-22
ARG CORE_VERSION=2.2.8
ARG CONSOLE_VERSION=2.2.8
ARG APISERVER_VERSION=0.1.0
ARG PLUGIN_SERVER_VERSION=2.2.8
ARG CONTROLLER_IMAGE=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/higress:2.2.8@sha256:e0855883809276d824218eb4e3061fa401decaed524b12b866e3e4716ceea2aa
ARG PILOT_IMAGE=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/pilot:2.2.8@sha256:5b8069bb8122cc6fbe4048029f221cc72e6d470a916cd844805ffa111fe85c57
ARG GATEWAY_IMAGE=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/gateway:2.2.8@sha256:05ccfe6db529b58fb4e3efcedd574a17d142abe8e5c1f033b579a057c23d8eab
ARG PLUGIN_SERVER_IMAGE=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/plugin-server:2.2.8@sha256:507770387263dc53343abc16a95c649ab14f987904cc81e228c2ac53541ecde9

FROM ${HUB}/api-server:${APISERVER_VERSION} AS apiserver
FROM ${CONTROLLER_IMAGE} AS controller
FROM ${PILOT_IMAGE} AS pilot
FROM ${GATEWAY_IMAGE} AS gateway
FROM ${HUB}/console:${CONSOLE_VERSION} AS console
FROM ${HUB}/eclipse-temurin:21-jre AS jdk
FROM ${PLUGIN_SERVER_IMAGE} AS plugin-server

FROM ${HUB}/base:${BASE_VERSION}

# Install API server
COPY --from=apiserver /apiserver /usr/local/bin/apiserver

# Install controller
COPY --from=controller /usr/local/bin/higress /usr/local/bin/higress

# Install pilot
COPY --from=pilot /usr/local/bin/pilot-discovery /usr/local/bin/pilot-discovery
COPY --from=pilot /usr/local/bin/higress-pilot-start.sh /usr/local/bin/higress-pilot-start.sh

# Install gateway
COPY --from=gateway /var/lib/istio/envoy/*.json /var/lib/istio/envoy/
COPY --from=gateway /var/lib/istio/envoy/*.so /var/lib/istio/envoy/
COPY --from=gateway /usr/local/bin/pilot-agent /usr/local/bin/pilot-agent
# Take the envoy binary from the very same (digest pinned) gateway image, so it
# always matches the bootstrap templates copied above. Downloading it from the
# GitHub proxy releases broke whenever the proxy release lagged the gateway
# release, and the image then shipped without any envoy binary at all.
COPY --from=gateway /usr/local/bin/envoy /usr/local/bin/envoy
COPY --from=gateway /usr/local/bin/higress-proxy-*.sh /usr/local/bin/
RUN chmod a+x /usr/local/bin/higress-proxy-container-init.sh; \
  sed -i 's/1337/0/g' /usr/local/bin/higress-proxy-container-init.sh; \
  /usr/local/bin/higress-proxy-container-init.sh
COPY --from=gateway /usr/local/bin/supercronic* /usr/local/bin/

# Install console
COPY --from=console /app /app

# Install plugin-server (nginx with wasm plugins)
COPY --from=plugin-server /usr/share/nginx/html/plugins /usr/share/nginx/html/plugins

# Install JDK required by console
ENV JAVA_HOME=/opt/java/openjdk
COPY --from=jdk $JAVA_HOME $JAVA_HOME
ENV PATH="${JAVA_HOME}/bin:${PATH}"

# Install supervisord, logrotate, cron and initialize related folders
# Also install yq, and verify that the envoy binary taken from the gateway
# image is present and runnable. Every step of the verification chain is
# joined with "&&" so that a missing binary fails the build instead of
# producing an image that cannot start the gateway.
RUN arch="$(dpkg --print-architecture)"; \
  case "$arch" in \
    amd64|arm64) ;; \
    *) echo "Unsupported architecture: $arch" && exit 1 ;; \
  esac; \
  apt-get update --allow-unauthenticated && \
  apt-get install --no-install-recommends -y --allow-unauthenticated \
    wget supervisor logrotate cron nginx binutils && \
  { apt-get upgrade -y --allow-unauthenticated || echo "apt-get upgrade failed, keeping the installed packages."; } && \
  apt-get clean && \
  rm -rf /var/log/*log /var/lib/apt/lists/* /var/log/apt/* /var/lib/dpkg/*-old /var/cache/debconf/*-old && \
  test -x /usr/local/bin/envoy && \
  { strip --strip-debug /usr/local/bin/envoy || echo "Failed to strip envoy, keeping its debug symbols."; } && \
  /usr/local/bin/envoy --version && \
  wget "https://github.com/mikefarah/yq/releases/latest/download/yq_linux_${arch##*-}" -O /usr/local/bin/yq && \
  chmod +x /usr/local/bin/yq && \
  test -x /usr/local/bin/yq && \
  mkdir -p /var/log/higress && \
  mkdir /data;

COPY ./supervisord/supervisord.conf /etc/supervisor/conf.d/supervisord.conf

# Initialize configurations
COPY ./meshConfig /etc/istio/config
COPY ./gateway/podinfo /etc/istio/pod
COPY ./scripts /usr/local/bin
COPY ./apiserver/config /app/kubeconfig
COPY ./config /opt/data/defaultConfig
COPY ./plugin-server/nginx.conf /etc/nginx/plugin-server/nginx.conf

EXPOSE 8080 8443 8001

ENTRYPOINT ["supervisord", "-c", "/etc/supervisor/conf.d/supervisord.conf"]
