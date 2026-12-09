package module

import "fmt"

// FormatBytes renders a byte count with IEC units: "10B", "1.5K", "200M".
// Modules use it for text in labels; the core uses it for units.
func FormatBytes(v float64) string {
	units := []string{"B", "K", "M", "G", "T", "P"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 || v >= 100 {
		return fmt.Sprintf("%.0f%s", v, units[i])
	}
	return fmt.Sprintf("%.1f%s", v, units[i])
}
