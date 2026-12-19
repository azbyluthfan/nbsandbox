#!/bin/sh
# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
#
# Checks a built runner image.
# Usage: runner-image/tests/image_test.sh nbsandbox-runner:dev

set -eu
IMAGE="${1:?image}"
fail=0
check() { if eval "$2"; then echo "  ok    $1"; else echo "  FAIL  $1"; fail=1; fi; }
inside() { docker run --rm --network none --entrypoint sh "$IMAGE" -c "$1"; }

echo "runner image tests: $IMAGE"
check "runs as uid 1000"            '[ "$(docker image inspect "$IMAGE" --format "{{.Config.User}}")" = "1000:1000" ]'
check "entrypoint is the wrapper"   'docker image inspect "$IMAGE" --format "{{json .Config.Entrypoint}}" | grep -q nbsandbox_runner.py'
check "HOME is /tmp"                'docker image inspect "$IMAGE" --format "{{json .Config.Env}}" | grep -q "HOME=/tmp"'
check "no setuid/setgid binaries"   '[ -z "$(inside "find / -xdev -type f -perm /6000 2>/dev/null")" ]'
check "python3 kernel installed"    'inside "jupyter kernelspec list" | grep -q python3'
check "core packages import"        'inside "python -c \"import papermill, nbconvert, ipykernel, numpy, pandas, matplotlib\""'

# shellcheck disable=SC2034 # used inside the eval'ed checks below
manifest=$(docker image inspect "$IMAGE" --format '{{index .Config.Labels "io.nbsandbox.manifest"}}')
check "manifest label present"      '[ -n "$manifest" ]'
check "manifest is valid JSON"      'printf "%s" "$manifest" | python3 -c "import json,sys; m=json.load(sys.stdin); assert m[\"status_schema_version\"]==2 and \"pandas\" in m[\"distributions\"] and m[\"import_names\"][\"sklearn\" if \"sklearn\" in m[\"import_names\"] else \"pandas\"]"'
check "manifest says its contract" 'printf "%s" "$manifest" | python3 -c "import json,sys; m=json.load(sys.stdin); assert m[\"contract\"]==1 and m[\"runner_version\"], m.get(\"contract\")"'
check "manifest maps imports"       'printf "%s" "$manifest" | python3 -c "import json,sys; m=json.load(sys.stdin); assert m[\"import_names\"][\"yaml\"]==[\"pyyaml\"], m[\"import_names\"].get(\"yaml\")"'
check "document packages import"    'inside "python -c \"import pptx, docx, openpyxl, xlsxwriter, reportlab, pypdf, seaborn\""'
# The documents workload builds a deck, a Word document, two workbooks and a
# PDF, and reads them back, then a chart and a PDF in many scripts (no
# missing glyphs); run with papermill as a run would, on a read-only root.
check "documents notebook runs"     'out=$(docker run --rm --network none --read-only --tmpfs /tmp -e NBSANDBOX_RUN_DIR=/tmp/run -e NBSANDBOX_OUTPUT_DIR=/tmp/run/artifacts \
  -v "$(cd "$(dirname "$0")/../../tests/workloads" && pwd)":/w:ro --entrypoint sh "$IMAGE" -c \
  "mkdir -p /tmp/run/artifacts && papermill -k python3 --cwd /tmp /w/documents.ipynb /tmp/run/out.ipynb >/tmp/pm.log 2>&1 || { tail -n 40 /tmp/pm.log; exit 1; }; cat /tmp/run/output.json" 2>&1) &&
  printf "%s" "$out" | python3 -c "import json,sys; o=json.load(sys.stdin); assert o[\"files\"]==[\"chart.png\",\"chart.xlsx\",\"deck.pptx\",\"report.docx\",\"report.pdf\",\"scripts.pdf\",\"scripts.png\",\"seaborn.png\",\"workbook.xlsx\"] and o[\"slides\"]==2 and o[\"docx_tables\"]==1 and o[\"xlsx_total\"]==\"=SUM(B2:B5)\" and o[\"pdf_pages\"]==1 and o[\"pdf_title\"] and o[\"glyph_warnings\"]==[] and o[\"pdf_glyphs_missing\"]==[] and o[\"pdf_words_missing\"]==[], o" || { printf "%s\n" "$out" | tail -n 40; false; }'
check "chart packages import"       'inside "python -c \"import altair, vl_convert\""'
# The charts example saves an Altair chart as one HTML page with the Vega
# libraries inlined (no <script src=http...>), a PNG and its spec, with no
# network, on a read-only root.
check "charts notebook runs"        'out=$(docker run --rm --network none --read-only --tmpfs /tmp -e NBSANDBOX_RUN_DIR=/tmp/run -e NBSANDBOX_OUTPUT_DIR=/tmp/run/artifacts \
  -v "$(cd "$(dirname "$0")/../../examples/notebooks" && pwd)":/w:ro --entrypoint sh "$IMAGE" -c \
  "mkdir -p /tmp/run/artifacts && papermill -k python3 --cwd /w /w/charts.ipynb /tmp/run/out.ipynb >/tmp/pm.log 2>&1 || { tail -n 40 /tmp/pm.log; exit 1; }; cat /tmp/run/output.json; ! grep -q \"<script src=.http\" /tmp/run/artifacts/chart.html && head -c 8 /tmp/run/artifacts/chart.png | grep -q PNG && echo inline-ok" 2>&1) &&
  printf "%s" "$out" | grep -q "\"files\": *\[\"chart.html\", *\"chart.png\", *\"chart.vl.json\"\]" && printf "%s" "$out" | grep -q inline-ok || { printf "%s\n" "$out" | tail -n 40; false; }'
# Fonts: matplotlib falls back across Noto, and its font list comes with the
# image (a run's MPLCONFIGDIR starts empty; the runner copies it in).
check "Noto fonts installed"        'inside "ls /usr/share/fonts/truetype/noto/NotoSans-Regular.ttf /usr/share/fonts/truetype/noto/NotoSansArabic-Regular.ttf /usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc" >/dev/null'
check "font list built in"          'inside "ls /opt/nbsandbox/matplotlib/fontlist-v*.json" >/dev/null'

# Their output only when they fail (the last 40 lines: the failures).
check "wrapper unit tests pass"     'out=$(docker run --rm --network none -v "$(cd "$(dirname "$0")/.." && pwd)":/src:ro --entrypoint python "$IMAGE" -B -m unittest discover -s /src/tests -q 2>&1) || { printf "%s\n" "$out" | tail -n 40; false; }'

[ $fail -eq 0 ] && echo "runner image tests: ok" || { echo "runner image tests: FAILED"; exit 1; }
