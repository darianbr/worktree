WTREE_PORT ?= 3001
WTREE_SLUG ?= wtree-example
SERVER_NAME ?= example

-include .makefiles/modules/wtree/Makefile

.makefiles/modules/%/Makefile:
	curl -sf https://darianbr.github.io/makefiles/fetch | bash /dev/stdin $*

.PHONY: help
help:
	@echo "Targets:"
	@echo "  make server      # start local test upstream"
	@echo "  make route-up    # register route via makefiles wtree module"
	@echo "  make route-down  # remove route via makefiles wtree module"
	@echo "  make route-status# show route/proxy status"
	@echo "  make wtree help  # module help"

.PHONY: server
server:
	go run . --port $(WTREE_PORT) --name $(SERVER_NAME)

.PHONY: route-up
route-up:
	$(MAKE) wtree up WTREE_PORT=$(WTREE_PORT) WTREE_SLUG=$(WTREE_SLUG)

.PHONY: route-down
route-down:
	$(MAKE) wtree down WTREE_SLUG=$(WTREE_SLUG)

.PHONY: route-status
route-status:
	$(MAKE) wtree status