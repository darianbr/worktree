WTREE_PORT ?= 3001
WTREE_SLUG ?= wtree-example
WTREE_LOCAL_BIN := $(abspath .makefiles/tools/wtree-dev)
WTREE_BIN ?= $(WTREE_LOCAL_BIN)
export WTREE_PORT WTREE_SLUG WTREE_BIN WTREE_LOCAL_BIN

# This checkout exercises its own sources, not a published release binary.
MF_DISPATCH_SETUP := wtree-build
MF_DISPATCH_SETUP_PAIRS := wtree:install wtree:add wtree:remove wtree:start wtree:stop wtree:status wtree:migrate-config

.PHONY: wtree-build
wtree-build:
	@if [ "$$WTREE_BIN" = "$$WTREE_LOCAL_BIN" ]; then \
		mkdir -p .makefiles/tools && go build -o "$$WTREE_LOCAL_BIN" ./cmd/wtree; \
	fi

# Build before the module's installer checks the destination, including under
# parallel aggregate install/status. Scoped invocations use the setup above.
mf-wtree-ensure: wtree-build

-include .makefiles/modules/wtree/Makefile

.makefiles/modules/%/Makefile:
	curl -sf https://darianbr.github.io/makefiles/fetch | bash /dev/stdin $*

.PHONY: start stop server
start:
	$(MAKE) wtree add
	$(MAKE) server

stop:
	$(MAKE) wtree remove

server:
	go run ./cmd/wtree-test-server --port "$$WTREE_PORT" --name example
