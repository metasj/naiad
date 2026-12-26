#!/bin/sh
# Translates a Naiad wiki's comments on this Mac. Everything stays in this script's folder, but for one small file that
# starts it when you sign in.
#   sh translator.sh install https://wiki.example.org root@SERVER
#   sh translator.sh status | pause | resume | remove
# The Mac asks the wiki for work; nothing can connect to the Mac.
set -eu
cd "$(dirname "$0")"
HERE=$(pwd)
NAME=org.naiad.translator
AGENT="$HOME/Library/LaunchAgents/$NAME.plist"
stop() { launchctl bootout "gui/$(id -u)/$NAME" 2>/dev/null || true; }
go() { stop; sleep 1; launchctl bootstrap "gui/$(id -u)" "$AGENT"; }
say() { echo; echo "$*"; }

# get FILE SHA256 ADDRESS: downloads with a progress bar and the time left, and goes on where it stopped
get() {
    if [ -f "$1" ]; then return 0; fi
    echo "$1"
    [ "$(shasum -a 256 "$1.part" 2>/dev/null | cut -d' ' -f1)" = "$2" ] || curl -fL -C - --retry 3 -o "$1.part" "$3" || { echo "The download stopped. The same command goes on from here."; exit 1; }
    if [ "$(shasum -a 256 "$1.part" | cut -d' ' -f1)" != "$2" ]; then
        rm "$1.part"
        echo "The file is not the expected one, so it was dropped. Run the same command again."
        exit 1
    fi
    mv "$1.part" "$1"
}

install_() {
    WIKI=${1:?Give the address of the wiki}; WIKI=${WIKI%/}
    SERVER=${2:?Give the server for ssh, for example root@203.0.113.5}
    [ "$(uname)" = Darwin ] || { echo "This script is for a Mac. Elsewhere, run translator.py by hand."; exit 1; }
    xcode-select -p >/dev/null 2>&1 || { echo "Apple's command line tools are missing. Run: xcode-select --install   and then this again."; exit 1; }
    GB=$(($(sysctl -n hw.memsize) / 1073741824))
    [ "$GB" -ge 16 ] || { echo "This Mac has $GB GB of memory. While it translates, the program needs up to 8, so it takes a Mac with 16 or more."; exit 1; }
    [ -d models/nllb-200-distilled-1.3B ] || [ "$(df -g . | awk 'NR==2{print $4}')" -ge 8 ] || { echo "It needs 8 GB of free disk."; exit 1; }

    say "1 of 5: Python and its libraries, a few minutes the first time"
    if ! .venv/bin/python -c "import llama_cpp, ctranslate2, tokenizers, py3langid" 2>/dev/null; then
        [ -x .uv/bin/uv ] || { /usr/bin/python3 -m venv .uv && .uv/bin/pip install -q --disable-pip-version-check uv; }
        export UV_PYTHON_INSTALL_DIR="$HERE/.python" UV_CACHE_DIR="$HERE/.cache"
        .uv/bin/uv venv -q --clear --managed-python --python 3.12 .venv
        .uv/bin/uv pip install --python .venv/bin/python llama-cpp-python==0.3.38 ctranslate2==4.9.5 "tokenizers==0.23.3" py3langid==0.4.0
        rm -rf .cache
    fi

    say "2 of 5: the translation models, 3.9 GB"
    mkdir -p models/nllb-200-distilled-1.3B
    H=https://huggingface.co
    N=$H/OpenNMT/nllb-200-distilled-1.3B-ct2-int8/resolve/70f572adafa4794890ce7826156a4209717855af
    get models/translategemma-4b-it.Q4_K_M.gguf 81200d03e843d2ec1ece6eeafe7d13cb6e5211e1fcd336ade55790b683a08330 $H/mradermacher/translategemma-4b-it-GGUF/resolve/d37868f759d2f817a43d28dd80cf9f982ffa62fd/translategemma-4b-it.Q4_K_M.gguf
    cd models/nllb-200-distilled-1.3B
    get model.bin 89dc4b9eb7f4dcd3ff36023c9b1c55fcecb47ddc0df97ab31b068ef9cf194940 $N/model.bin
    get shared_vocabulary.json af53bfd0e6f726209e7325e45b87ab3b14e5856f7d42d7b9be91de3287c45267 $N/shared_vocabulary.json
    get tokenizer.json e316b82de11d0f951f370943b3c438311629547285129b0b81dadabd01bca665 $N/tokenizer.json
    get config.json bb11352c2579e31d4251500cd3d813beb6ab083c8a60268db52e9698c1c9cda2 $N/config.json
    cd "$HERE"

    say "3 of 5: one test sentence, to see that the models run here"
    .venv/bin/python translator.py --test models/translategemma-4b-it.Q4_K_M.gguf sw=models/nllb-200-distilled-1.3B

    say "4 of 5: the wiki's account for this program"
    if [ ! -s token ]; then
        (umask 077; ssh "$SERVER" 'sh -s' < account.sh > token.new) || { rm -f token.new; exit 1; }
        mv token.new token
    fi

    say "5 of 5: starting it, now and whenever you sign in"
    mkdir -p "$HOME/Library/LaunchAgents"
    cat > "$AGENT" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$NAME</string>
<key>ProgramArguments</key><array><string>$HERE/.venv/bin/python</string><string>$HERE/translator.py</string><string>$WIKI</string><string>$HERE/models/translategemma-4b-it.Q4_K_M.gguf</string><string>sw=$HERE/models/nllb-200-distilled-1.3B</string></array>
<key>EnvironmentVariables</key><dict><key>NAIAD_TOKEN_FILE</key><string>$HERE/token</string></dict>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ThrottleInterval</key><integer>300</integer>
<key>StandardOutPath</key><string>$HERE/log.txt</string><key>StandardErrorPath</key><string>$HERE/log.txt</string>
</dict></plist>
P
    go
    for i in 1 2 3 4 5 6 7 8 9 10; do
        sleep 2
        if tail -1 log.txt 2>/dev/null | grep -q '^Ready'; then
            say "Done. Pick a language above the comments of any page to see it work."
            return 0
        fi
    done
    say "It has not said that it is ready. The end of its log:"
    tail -5 log.txt 2>/dev/null || true
    return 1
}

case "${1:-}" in
install) shift; install_ "$@" ;;
status)
    if launchctl print "gui/$(id -u)/$NAME" 2>/dev/null | grep -q 'state = running'; then echo "Running. The latest from its log:"; else echo "Not running. The latest from its log:"; fi
    tail -5 log.txt 2>/dev/null || echo "(empty)" ;;
pause) stop; [ ! -f "$AGENT" ] || mv "$AGENT" "$HERE/paused.plist"; echo "Paused, also after a restart. To go on: sh translator.sh resume" ;;
resume) [ ! -f paused.plist ] || mv paused.plist "$AGENT"; go; echo "Running again." ;;
remove) stop; rm -f "$AGENT" paused.plist token; echo "Removed. This folder still holds the models; put it in the Trash to free 5 GB." ;;
*) sed -n '2,7p' "$0" | cut -c3-; exit 2 ;;
esac
