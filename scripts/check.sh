#!/bin/bash
# Check a running Mouthpiece: scripts/check.sh BASE_URL TOKEN_FILE [OUTPUT_DIR]
# Speaks English and Korean in both voices, and a sentence in every other language, and checks what it must refuse.
set -uo pipefail
base=${1:?usage: check.sh BASE_URL TOKEN_FILE [OUTPUT_DIR]}
token_file=${2:?usage: check.sh BASE_URL TOKEN_FILE [OUTPUT_DIR]}
base=${base%/}
out=${3:-$(mktemp -d)}
mkdir -p "$out"
failed=0

# The token goes to curl on standard input, so it never shows in a process list.
ask() {
    printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\r\n' < "$token_file")" |
        curl --config - --noproxy '*' -sS --max-time 60 "$@"
}
expect() { # name, wanted, got
    if [[ "$2" == "$3" ]]; then printf 'ok    %s\n' "$1"; else printf 'FAIL  %s: wanted %s, got %s\n' "$1" "$2" "$3"; failed=1; fi
}
speak() { # name, JSON, media type
    local got
    got=$(ask -o "$out/$1" -D "$out/$1.headers" -w '%{http_code} %{content_type} %{time_total}' \
        -H 'Content-Type: application/json' -d "$2" "$base/v1/speak")
    expect "$1" "200 $3" "${got% *}"
    printf '      %s s of audio, made in %s ms, %s s in all\n' \
        "$(awk 'tolower($1)=="mouthpiece-duration:"{printf "%s",$2+0}' "$out/$1.headers")" \
        "$(awk 'tolower($1)=="mouthpiece-elapsed-ms:"{printf "%s",$2+0}' "$out/$1.headers")" "${got##* }"
    rm -f "$out/$1.headers"
}

printf '%s: %s\n' "$base" "$(curl --noproxy '*' -sS --max-time 10 "$base/healthz")"
expect 'refuses a missing token' 401 "$(curl --noproxy '*' -s --max-time 10 -o /dev/null -w '%{http_code}' -d '{}' "$base/v1/speak")"
expect 'accepts the token' 200 "$(ask -o /dev/null -w '%{http_code}' "$base/v1/info")"
expect 'refuses an unknown language' 400 "$(ask -o /dev/null -w '%{http_code}' -d '{"text":"Hello","language":"xx"}' "$base/v1/speak")"
expect 'refuses empty text' 422 "$(ask -o /dev/null -w '%{http_code}' -d '{"text":" ","language":"en"}' "$base/v1/speak")"
ko='고객센터 전화번호는 010-1234-5678입니다. 오후 3시 30분에 Apple TV에서 Netflix 앱을 다시 켜고, Wi-Fi 비밀번호를 입력해 주세요. 새 리모컨은 15,000원입니다.'
en='Call the support line at 555-0134 after 3:30 p.m. Then open Netflix on your Apple TV and type the Wi-Fi password again. The new remote costs $24.99.'
for voice in female male; do
    speak "ko-$voice.mp3" "{\"text\":\"$ko\",\"language\":\"ko\",\"voice\":\"$voice\"}" audio/mpeg
    speak "en-$voice.mp3" "{\"text\":\"$en\",\"language\":\"en\",\"voice\":\"$voice\"}" audio/mpeg
done
while IFS='|' read -r language text; do
    speak "$language.wav" "{\"text\":\"$text\",\"language\":\"$language\",\"format\":\"wav\"}" audio/wav
done <<'EOF'
ar|لقد أصلحت ثلاثة ملفات، والآن تنجح جميع الاختبارات.
cs|Opravil jsem tři soubory a všechny testy teď procházejí.
de|Ich habe drei Dateien geändert, und alle Tests laufen jetzt durch.
es|He corregido tres archivos y ahora pasan todas las pruebas.
fa|من سه فایل را درست کردم و حالا همه آزمایش‌ها موفق هستند.
fr|J'ai corrigé trois fichiers et tous les tests passent maintenant.
hi|मैंने तीन फ़ाइलें ठीक कर दी हैं और अब सारे परीक्षण सफल हैं।
it|Ho corretto tre file e adesso tutti i test passano.
pt|Eu corrigi três arquivos e agora todos os testes passam.
ru|Я исправил три файла, и теперь все тесты проходят.
uk|Я виправив три файли, і тепер усі тести проходять.
zh|我修改了三个文件，现在所有的测试都通过了。
EOF
speak short.wav '{"text":"Hello.","language":"en","format":"wav"}' audio/wav
printf 'Clips are in %s\n' "$out"
exit $failed
