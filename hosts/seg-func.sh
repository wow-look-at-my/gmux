
	seg() {
		i=$1
		s=
		for k in 1 2 3 4
		do
			set -- a b c d e f g h i j k l m n o p q r s t u v w x y z
			shift $((i % 26))
			s=$1$s
			i=$((i / 26))
		done
		printf %s "$s"
	}
