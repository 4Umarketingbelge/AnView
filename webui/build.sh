#!/bin/sh
# Сборка интерфейса в один файл ../web/dist.html
set -e; cd "$(dirname "$0")"; [ -d node_modules ] || npm install --no-audit --no-fund; mkdir -p ../web
node_modules/.bin/esbuild main.js --bundle --minify --target=es2020 --charset=utf8 --outfile=/tmp/anview.js --log-level=warning
python3 - <<'P'
h=open('index.html').read(); js=open('/tmp/anview.js').read().replace('</script','<\\/script')
h=h.replace('/*CSS*/',open('style.css').read()).replace('/*JS*/',js)
open('../web/dist.html','w').write(h)
P
ls -la ../web/dist.html
