#!/bin/sh
# Runs inside each distro container (see docker-compose.yml). Starts with no
# OCR engine, installs it with the one-line command, reads the fixtures.
set -u
case "$(uname -m)" in
  x86_64) A=amd64 ;;
  aarch64|arm64) A=arm64 ;;
  *) echo "unsupported arch $(uname -m)"; exit 2 ;;
esac
AOS=/dist/aos-linux-$A
SCORE=/dist/score-linux-$A
. /etc/os-release
echo "=== $PRETTY_NAME ($A), user $(id -un)"

fail=0
check() { # check <name> <exit status of the thing checked>
  if [ "$2" -eq 0 ]; then echo "PASS  $1"; else echo "FAIL  $1"; fail=1; fi
}

echo "--- before: no engine installed"
$AOS ocr status
if command -v tesseract >/dev/null 2>&1; then
  echo "tesseract is already in this image; the install steps below are a no-op"
fi
out=$($AOS ocr file /fixtures/clean_paragraph.png 2>&1)
status=$?
echo "$out"
if command -v tesseract >/dev/null 2>&1; then
  check "ocr file works" "$status"
else
  [ "$status" -ne 0 ] && echo "$out" | grep -q 'aos ocr install'
  check 'ocr file without an engine fails and points at: aos ocr install' $?
fi

if [ "${PRE_UPGRADE:-}" = 1 ]; then
  # Arch images ship without a synced package database. A real Arch machine
  # is kept up to date, so bring this one to that state first.
  echo "--- bring the package database up to date (aos pkg upgrade)"
  # pacman 7 sandboxes its downloads with seccomp, which fails in an emulated
  # (amd64 on arm64) container. Switch the sandbox off here only.
  sed -i '/^\[options\]/a DisableSandbox' /etc/pacman.conf
  $AOS pkg upgrade >/tmp/upgrade.log 2>&1 || tail -15 /tmp/upgrade.log
  $AOS pkg upgrade >/dev/null 2>&1
  check "aos pkg upgrade" $?
fi

if [ "${PREINSTALLED:-}" = 1 ]; then
  echo "--- image already has tesseract: install must not touch it"
  $AOS ocr install | tee /tmp/pre.txt
  grep -q 'already installed' /tmp/pre.txt; check 'ocr install says already installed (no root, no package manager)' $?
fi

echo "--- install"
$AOS ocr install --dry-run
$AOS ocr install
check "aos ocr install" $?
$AOS ocr install
check "aos ocr install again is a no-op" $?

echo "--- after"
$AOS ocr status
$AOS ocr status | grep -q 'NOT installed'
[ $? -ne 0 ]; check "status says installed" $?
tesseract --list-langs 2>&1 | grep -qx eng
check "english language data present (tesseract --list-langs)" $?

echo "--- read the fixtures"
$SCORE -aos "$AOS" -fixtures /fixtures -label "$PRETTY_NAME tesseract"
check "fixtures: clean images read back, buttons found in their boxes" $?

echo "--- config"
$AOS ocr config set lang=eng >/dev/null
check "ocr config set lang=eng" $?
$AOS ocr config set engine=vision >/dev/null 2>&1
[ $? -ne 0 ]; check "an engine this OS cannot run is refused" $?
$AOS ocr config | grep -q '"tesseract"'
check "ocr config shows the effective config" $?

echo "--- tesseract already installed: one-line config"
custom="${HOME:-/root}/custom/bin"
mkdir -p "$custom" && ln -sf "$(command -v tesseract)" "$custom/my-tesseract"
$AOS ocr config set bin="$custom/my-tesseract" >/dev/null
check 'ocr config set bin=<existing tesseract off PATH>' $?
$AOS ocr status | grep -q "$custom/my-tesseract"
check 'status shows the configured program' $?
$AOS ocr file /fixtures/clean_numbers.png | grep -q "Invoice #4821"
check 'ocr file reads through the configured program' $?
$AOS ocr config set bin=/nope/tesseract >/dev/null 2>&1
[ $? -ne 0 ]; check "a bin path that is not a file is refused" $?

if [ "${OCR_SCREEN:-}" = 1 ]; then
  echo "--- screen (Xvfb)"
  $AOS pkg refresh >/dev/null 2>&1
  $AOS pkg install xvfb imagemagick x11-xserver-utils xdotool wmctrl >/dev/null 2>&1
  check "install the X tools" $?
  xvfb-run -a -s "-screen 0 1280x800x24" sh -c '
    display -window root /fixtures/clean_paragraph.png &
    sleep 2
    '"$AOS"' ocr screen --region=0,0,700,200 > /tmp/screen.txt 2>/tmp/screen.err
    echo "exit $?" > /tmp/screen.status
  '
  cat /tmp/screen.txt /tmp/screen.err 2>/dev/null
  grep -qi 'quick brown fox' /tmp/screen.txt && grep -qi 'liquor jugs' /tmp/screen.txt
  check "ocr screen reads the fixture shown on the X root window" $?
fi

[ "$fail" -eq 0 ] && echo "RESULT $PRETTY_NAME: PASS" || echo "RESULT $PRETTY_NAME: FAIL"
exit $fail
