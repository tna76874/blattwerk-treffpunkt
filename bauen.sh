#!/bin/sh
# Baut den Server und das Pflegeprogramm (blattwerk-pflege) zum Herunterladen für alle Systeme nach dist/. Linux als ZIP, damit die Datei ausführbar bleibt.
# Andere Startseite: WEBSEITE="https://meine.seite" sh bauen.sh
set -eu
cd "$(dirname "$0")"; Z=dist; T=$(mktemp -d); trap 'rm -rf "$T"' EXIT; mkdir -p "$Z"
export CGO_ENABLED=0
for s in windows/amd64 linux/amd64 linux/arm64; do GOOS=${s%/*} GOARCH=${s#*/} go build -trimpath -ldflags "-s -w ${WEBSEITE:+-X main.webseite=$WEBSEITE}" -o "$T/${s%/*}-${s#*/}" ./programm; GOOS=${s%/*} GOARCH=${s#*/} go build -trimpath -ldflags "-s -w" -o "$T/pflege-${s%/*}-${s#*/}" ./pflege/kommando; done
cp "$T/windows-amd64" "$Z/blattwerk-treffpunkt.exe"; cp "$T/pflege-windows-amd64" "$Z/blattwerk-pflege.exe"
python3 - "$T" "$Z" <<'P'
import sys, zipfile
T, Z = sys.argv[1:]
def packe(name, daten, was='blattwerk-treffpunkt'):
    i = zipfile.ZipInfo(was, (2026, 1, 1, 0, 0, 0)); i.create_system = 3; i.external_attr = 0o100755 << 16; i.compress_type = zipfile.ZIP_DEFLATED
    with zipfile.ZipFile(f'{Z}/{name}', 'w') as z: z.writestr(i, daten)
lies = lambda n: open(f'{T}/{n}', 'rb').read()
packe('blattwerk-treffpunkt-linux.zip', lies('linux-amd64')); packe('blattwerk-treffpunkt-linux-arm.zip', lies('linux-arm64'))
packe('blattwerk-pflege-linux.zip', lies('pflege-linux-amd64'), 'blattwerk-pflege'); packe('blattwerk-pflege-linux-arm.zip', lies('pflege-linux-arm64'), 'blattwerk-pflege')
P
# Lizenztexte der eingebauten Bausteine
{ echo "Go"; cat "$(go env GOROOT)/LICENSE"; go list -m -f '{{if not .Main}}{{.Path}} {{.Dir}}{{end}}' all | while read -r n d; do [ -n "$d" ] && [ -f "$d/LICENSE" ] || continue; printf '\n\n%s\n' "$n"; cat "$d/LICENSE"; done; } > "$Z/lizenzen.txt"
ls -l "$Z"
