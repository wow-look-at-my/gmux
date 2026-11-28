printf 'primary one\nprimary two\n'
printf '\033[?1049h\033[2J\033[3;5Halternate text\033[10;1Hbottom'
exec sleep 600