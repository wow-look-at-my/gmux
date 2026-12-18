
	scriptkind() {
		for c in script mkfifo split tail stty cat wc
		do
			command -v $c >/dev/null 2>&1 || return 1
		done
		if script -qfec true /dev/null >/dev/null 2>&1 </dev/null
		then
			printf linux
			return 0
		fi
		if script -q /dev/null true >/dev/null 2>&1 </dev/null
		then
			printf bsd
			return 0
		fi
		return 1
	}
