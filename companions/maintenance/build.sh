#!/bin/sh
set -eu
cd "$(dirname "$0")"
: "${JM_MINECRAFT_CP:?Provide the Paper and Velocity API classpath}"
out=$(mktemp -d)
trap 'rm -r "$out"' EXIT
javac -proc:none -encoding UTF-8 --release 17 -cp "$JM_MINECRAFT_CP" -d "$out" src/*.java
mkdir -p build
jar --create --file build/JMWindow.jar --date=2024-01-01T00:00:00Z -C "$out" jm plugin.yml velocity-plugin.json
