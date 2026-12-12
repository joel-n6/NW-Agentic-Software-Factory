package github

func nativeExecutableMagic(magic [4]byte) bool {
	return magic == [4]byte{0x7f, 'E', 'L', 'F'}
}
