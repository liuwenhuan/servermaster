#!/bin/sh
# Test users for the root-elevation tests (Test*Qele*): run after dev/fleet/up.sh; `qele-setup.sh down` removes them.
#   qelenopw   on all four: key login, passwordless sudo (installs sudo where missing)
#   qelepw     on ubuntu: sudo needs its password; logs in with that password on an extra sshd <container ip>:2222
#   qelenosudo on ubuntu: no sudo rights;  qelentty on ubuntu: NOPASSWD but `requiretty`
P=vpsm-fleet
if [ "$1" = down ]; then
  docker exec $P-ubuntu-1 sh -c 'kill $(cat /run/qele-sshd.pid) 2>/dev/null; for u in qelepw qelenosudo qelentty; do userdel -r $u 2>/dev/null; rm -f /etc/sudoers.d/$u; done'
  for c in debian ubuntu rocky alpine; do docker exec $P-$c-1 sh -c 'userdel -r qelenopw 2>/dev/null || deluser --remove-home qelenopw 2>/dev/null; rm -f /etc/sudoers.d/qelenopw'; done
  exit 0
fi
for c in debian ubuntu rocky alpine; do
  docker exec $P-$c-1 sh -c '
    if ! command -v sudo >/dev/null; then
      if command -v apk >/dev/null; then apk add --no-cache sudo shadow >/dev/null
      elif command -v apt-get >/dev/null; then apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sudo >/dev/null
      else dnf install -y -q sudo >/dev/null; fi
    fi
    id qelenopw >/dev/null 2>&1 || { if [ -f /etc/alpine-release ]; then adduser -D -s /bin/sh qelenopw; echo "qelenopw:Alp-pw1" | chpasswd; else useradd -m -s /bin/bash qelenopw; fi; }
    mkdir -p /home/qelenopw/.ssh /etc/sudoers.d; cp /root/.ssh/authorized_keys /home/qelenopw/.ssh/; chown -R qelenopw: /home/qelenopw/.ssh; chmod 700 /home/qelenopw/.ssh
    echo "qelenopw ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/qelenopw; chmod 440 /etc/sudoers.d/qelenopw
    grep -q includedir /etc/sudoers || echo "#includedir /etc/sudoers.d" >> /etc/sudoers'
done
docker exec $P-ubuntu-1 sh -c '
  for u in qelepw qelenosudo qelentty; do id $u >/dev/null 2>&1 || useradd -m -s /bin/bash $u; mkdir -p /home/$u/.ssh; cp /root/.ssh/authorized_keys /home/$u/.ssh/; chown -R $u: /home/$u/.ssh; chmod 700 /home/$u/.ssh; done
  echo "qelenosudo:Nosudo-pw1" | chpasswd; echo "qelentty:Tty-pw1" | chpasswd; echo "qelepw:setup-pw1" | chpasswd
  echo "qelepw ALL=(ALL) ALL" > /etc/sudoers.d/qelepw
  printf "Defaults:qelentty requiretty\nqelentty ALL=(ALL) NOPASSWD:ALL\n" > /etc/sudoers.d/qelentty; chmod 440 /etc/sudoers.d/qele*
  mkdir -p /run/sshd; [ -f /run/qele-sshd.pid ] && kill -0 $(cat /run/qele-sshd.pid) 2>/dev/null || /usr/sbin/sshd -p 2222 -o PasswordAuthentication=yes -o PidFile=/run/qele-sshd.pid'
