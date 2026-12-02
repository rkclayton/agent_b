package agent

func nullableInt(value int) *int {
	if value < 0 {
		return nil
	}
	return &value
}
