#!/bin/sh
# Test target: sshd with key-only root login. The public key is mounted at /keys/authorized_keys.
# Installs openssh on first start (no image build needed, works behind a broken daemon proxy).
set -e
if [ ! -x /usr/sbin/sshd ]; then
  if command -v apk >/dev/null; then apk add --no-cache openssh-server >/dev/null
  elif command -v apt-get >/dev/null; then apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends openssh-server procps iproute2 >/dev/null && rm -rf /var/lib/apt/lists/*
  elif command -v dnf >/dev/null; then dnf install -y -q openssh-server procps-ng iproute hostname >/dev/null && dnf clean all >/dev/null
  fi
fi
mkdir -p /root/.ssh /run/sshd /var/run/sshd
cp /keys/authorized_keys /root/.ssh/authorized_keys
chmod 700 /root/.ssh && chmod 600 /root/.ssh/authorized_keys
ssh-keygen -A >/dev/null
exec /usr/sbin/sshd -D -e -o PermitRootLogin=prohibit-password -o PasswordAuthentication=no
