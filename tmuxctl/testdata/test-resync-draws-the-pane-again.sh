printf '\033[31mred line\033[0m\n'
i=0; while [ $i -lt 40 ]; do echo "history $i"; i=$((i+1)); done
printf 'a long line that wraps: %s\n' "$(printf 'x%.0s' $(seq 1 120))"
printf '\033[1;32mgreen bold\033[0m\n'
printf '\033[?1h\033=\033[?1002h\033[?1006h\033[4h\033[5;20r\033[8;3Hcursor here'
exec sleep 600