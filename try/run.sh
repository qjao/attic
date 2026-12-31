A=127.0.0.1:8890/api; P() { curl -s -m 9 -X POST -H 'X-Attic: 1' -d "$2" $A/$1; echo; }
go build -o try/setup.exe ./try/setup && go build -o try/Attic.exe . || exit 1
T=$(cygpath -m "$RUNNER_TEMP"); for n in "Moss Rally [Some Tag]" "Fern Hollow [Some Tag]"; do mkdir -p "$T/drive/$n"; cp try/setup.exe "$T/drive/$n/setup.exe"; done
./try/Attic.exe -stay -quiet -port 8890 -data "$T/data" >/dev/null 2>&1 &
for i in $(seq 30); do sleep .5; curl -s -m 1 $A/state >/dev/null && break; done
P settings "{\"settings\":{\"roots\":[\"$T/drive\"],\"shelf\":\"$T/pc\",\"ignore\":[],\"limitGB\":0,\"steam\":false}}"; sleep 2
for i in $(curl -s $A/state | python -c "import json,sys; print(*[c['id'] for g in json.load(sys.stdin)['games'] for c in g['copies'] if c['source']!='local'])" | tr -d '\r'); do P start "{\"id\":\"$i\"}"; done
show() { echo "== $1"; curl -s $A/state | python -c "
import json,sys
for g in json.load(sys.stdin)['games']: print('==  ', g['title'], [(c['path'],c.get('running')) for c in g['copies']])"; }
sleep 4; show 'after 4 s'; sleep 32; show 'after 36 s'; sed 's/^/== /' "$T/data/attic.log"; P quit '{}'
