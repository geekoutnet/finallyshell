# A disposable Remote Desktop server for the built-in client's live tests
# (internal/rdpnative TestLive, internal/app TestBuiltinRDPLive): xrdp with
# an Openbox session that starts an xterm, and xclip, which the tests run
# to read and fill the session's clipboard. Never expose it beyond
# 127.0.0.1: its user and password are in this file.
#
#   docker build -t finallyshell-xrdp native/rdpcore/xrdp
#   docker run -d --name finallyshell-xrdp -p 127.0.0.1:33890:3389 finallyshell-xrdp
#
# It logs in with TLS alone, as xrdp has no NLA: set the host's NLA off
# (NoNLA), or the client logs in with the password all the same.
FROM debian:bookworm-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      xrdp xorgxrdp openbox xterm xclip dbus-x11 x11-xserver-utils fonts-dejavu-core ssl-cert \
 && rm -rf /var/lib/apt/lists/*
RUN useradd -m -s /bin/bash rdpuser && echo 'rdpuser:rdp-test-pass' | chpasswd && adduser xrdp ssl-cert
RUN printf '#!/bin/sh\nxsetroot -solid "#2a6db0"\nxterm -geometry 80x24+40+40 -e "echo finallyrdp test; exec bash" &\nexec openbox\n' > /etc/xrdp/startwm.sh \
 && chmod +x /etc/xrdp/startwm.sh
EXPOSE 3389
CMD ["/bin/sh", "-c", "rm -f /var/run/xrdp/*.pid; xrdp-sesman && exec xrdp --nodaemon"]
