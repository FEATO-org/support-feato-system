package interfaces

import "fmt"

func interfaceToString(source interface{}) string {
	return fmt.Sprintf("%v", source)
}
