
	dec() {
		v=$(printf "${1#x}x")
		v=${v%x}
	}
