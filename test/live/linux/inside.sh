#!/bin/sh
# Runs inside the container: a virtual screen, a terminal, then a real
# task and the benchmark, all through `aos live`.
set -eu
export DISPLAY=:99 AOS_NO_SKILL_AUTOINSTALL=1 HOME=/tmp/home
mkdir -p "$HOME"
Xvfb :99 -screen 0 1280x800x24 >/dev/null 2>&1 &
sleep 1
xterm -geometry 90x25+40+40 -e sh -c 'cd /tmp && exec sh' &
sleep 1.5
xdotool mousemove 400 300
AOS=/work/bin/aos

echo "== without a notice it must refuse"
$AOS live start --observe >/tmp/r.txt 2>&1 && echo "REFUSAL MISSING" || echo "refused: $(tr -d '\n' </tmp/r.txt | cut -c1-160)"
echo "== task: type a command in the terminal through aos live, check its effect"
rm -f /tmp/live-ok.txt
START=$($AOS live start --observe --no-notice)
LEASE=$(echo "$START" | sed -n 's/.*"lease":"\([0-9a-f]*\)".*/\1/p')
echo "$START" | sed "s/$LEASE/<lease>/"
sleep 1
$AOS live act type "echo hello-live > /tmp/live-ok.txt" --lease="$LEASE" --wait >/tmp/a1.json
$AOS live act key Return --lease="$LEASE" --wait >/tmp/a2.json
sleep 0.5
if [ "$(cat /tmp/live-ok.txt 2>/dev/null)" = "hello-live" ]; then echo "TASK OK"; else echo "TASK FAILED"; cat /tmp/a1.json /tmp/a2.json; fi
$AOS live events --since=0 --wait=0 --max=1000 | tr ',' '\n' | grep -c '"kind":"frame"' | sed 's/^/frame events: /'
$AOS live stop >/dev/null

echo "== bench"
/work/bin/bench -aos $AOS -start "--observe --no-notice" -n ${N:-20} -type x -gap 400ms -takeover "xdotool mousemove 5 5"
echo "== estop with nothing running"
$AOS live estop
