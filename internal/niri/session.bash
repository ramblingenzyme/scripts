# Sourced by runit services that need your graphical session: niri's socket, Wayland, and the
# session's PipeWire and D-Bus. A boot-time service has none of that, so this finds a niri of
# yours, exports $niri (its PID) and its environment, or sleeps and exits so runit tries again.
# -u leaves out the greeter's niri, which runs as another user.

# `niri msg` clients are called niri too; only the compositor has a socket named after its PID,
# niri.wayland-1.343.sock, which also rules out one left by a crashed niri. The last found is the
# newest, should there be two sessions.
runtime=/run/user/$(id -u)
niri=
for pid in $(pgrep -u "$USER" -x niri); do
  sockets=("$runtime"/niri.*."$pid".sock)
  if [[ -S ${sockets[0]} ]]; then
    niri=$pid
    export NIRI_SOCKET=${sockets[0]}
  fi
done
if [[ -z $niri ]]; then
  sleep 5
  exit 1
fi
name=${NIRI_SOCKET##*/niri.}
export WAYLAND_DISPLAY=${name%."$niri".sock}
while IFS= read -r -d '' var; do
  case $var in XDG_RUNTIME_DIR=* | DBUS_SESSION_BUS_ADDRESS=*) export "$var" ;; esac
done <"/proc/$niri/environ"
