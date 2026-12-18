#!/bin/bash
set -eu
[[ ${1:-} =~ ^1[0-9]{2}$ ]] || exit 1
box=$1
while IFS= read -r line && [[ -n $line ]]; do :; done
cd /var/spool/asterisk/voicemail
shopt -s nullglob
prompts=/opt/tg2sip/prompts/mail

scan() {
  new=() old=()
  local file
  for file in "$box"-*.wav; do
    [[ $file =~ ^[0-9]+-[0-9]+\.[0-9]+\.wav$ && ! -L $file && $(stat -c %s "$file") -gt 44 ]] || continue
    if [[ -e $file.heard ]]; then old+=("$file"); else new+=("$file"); fi
  done
}

notify() {
  scan
  printf 'EXEC MinivmMWI %s@tgvm,0,%s,%s\n' "$box" "${#new[@]}" "${#old[@]}"
  IFS= read -r response
}

play() {
  printf 'STREAM FILE %s "#"\n' "$1"
  IFS= read -r response
  [[ $response == '200 result=0 '* || $response == '200 result=35 '* ]] || exit 0
}

number() {
  local n=$1 i
  if ((n >= 1000)); then
    for ((i=0; i<${#n}; i++)); do play "$prompts/${n:i:1}"; done
    return
  fi
  if ((n >= 100)); then play "$prompts/$((n/100*100))"; n=$((n%100)); fi
  if ((n >= 20)); then play "$prompts/$((n/10*10))"; n=$((n%10)); fi
  if ((n)); then
    if [[ ${2:-} == count && $n == 1 ]]; then play "$prompts/n1"; else play "$prompts/$n"; fi
  fi
}

if [[ ${2:-} == sync ]]; then
  if [[ ${3:-} =~ ^$box-[0-9]+\.[0-9]+$ && -f .$3.wav ]]; then
    mv -n -- ".$3.wav" "$3.wav"
  fi
  notify
  exit 0
fi
scan
count=${#new[@]}
if ((count)); then
  play "$prompts/intro"
  number "$count" count
  form=many
  if ((count%100 < 11 || count%100 > 14)); then
    case $((count%10)) in 1) form=one ;; 2|3|4) form=few ;; esac
  fi
  play "$prompts/$form"
else
  play "$prompts/none"
fi

index=0
queue() {
  local i file
  for ((i=$#; i>0; i--)); do
    file=${!i}
    play "$prompts/item"
    number "$((++index))"
    play "$PWD/${file%.wav}"
    if [[ $response == '200 result=0 '* && ! -e $file.heard ]]; then
      touch "$file.heard"
      notify
    fi
  done
}
archive=("${old[@]}")
queue "${new[@]}"
if ((${#archive[@]})); then play "$prompts/old"; queue "${archive[@]}"; fi
play /opt/tg2sip/prompts/beep
