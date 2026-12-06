package bridgelaravel_test

import (
	"go.laravel.com"
	bridgelaravel "go.ske.io/bridge/laravel"
)

func Example() {
	_ = laravel.Options{
		Packages: []laravel.Package{bridgelaravel.New()},
	}
}
