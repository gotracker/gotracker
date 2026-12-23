package vst

const maxProbeDiagnostics = 4 << 10

type probeDiagnostics []byte

func (buffer *probeDiagnostics) Write(data []byte) (int, error) {
	keep := min(len(data), maxProbeDiagnostics-len(*buffer))
	*buffer = append(*buffer, data[:keep]...)
	return len(data), nil
}
