WTREE_PORT ?= 3001
WTREE_SLUG ?= wtree-example
export WTREE_PORT WTREE_SLUG

-include .makefiles/modules/wtree/Makefile

.makefiles/modules/%/Makefile:
	curl -sf https://darianbr.github.io/makefiles/fetch | bash /dev/stdin $*

.PHONY: start stop routes server
start:
	$(MAKE) wtree start
	$(MAKE) server

stop:
	$(MAKE) wtree stop

routes:
	$(MAKE) wtree routes

server:
	go run ./cmd/wtree-test-server --port $(WTREE_PORT) --name example
