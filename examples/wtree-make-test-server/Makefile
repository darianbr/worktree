WTREE_PORT ?= 3001
WTREE_SLUG ?= wtree-example
SERVER_NAME ?= example
WTREE_CERT_DIR ?= $(CURDIR)/.certs
WTREE_CERT_FILE ?= $(WTREE_CERT_DIR)/fullchain.pem
WTREE_KEY_FILE ?= $(WTREE_CERT_DIR)/privkey.pem
WTREE_SELINUX_RELABEL ?= 1
WTREE_BIN ?= $(CURDIR)/.makefiles/tools/wtree-dev
export WTREE_BIN

-include .makefiles/modules/wtree/Makefile

.makefiles/modules/%/Makefile:
	curl -sf https://darianbr.github.io/makefiles/fetch | bash /dev/stdin $*

.PHONY: example-help
example-help:
	@echo "Targets:"
	@echo "  make server      # start local test upstream"
	@echo "  make certs       # generate local wildcard TLS cert for testing"
	@echo "  make route-up    # register route via makefiles wtree module"
	@echo "  make route-down  # remove route via makefiles wtree module"
	@echo "  make route-status# show route/proxy status"
	@echo "  make help        # module help"

.PHONY: certs
certs:
	@mkdir -p "$(WTREE_CERT_DIR)"
	@if [[ -f "$(WTREE_CERT_FILE)" && -f "$(WTREE_KEY_FILE)" ]]; then \
		echo "TLS certs already exist at $(WTREE_CERT_DIR)"; \
	else \
		openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 7 \
			-keyout "$(WTREE_KEY_FILE)" \
			-out "$(WTREE_CERT_FILE)" \
			-subj '/CN=*.wtree.dev' \
			-addext 'subjectAltName=DNS:*.wtree.dev'; \
		echo "Generated $(WTREE_CERT_FILE) and $(WTREE_KEY_FILE)"; \
	fi

.PHONY: ensure-non-root
ensure-non-root:
	@if [[ "$$(id -u)" = "0" ]]; then \
		echo "Run route commands as your normal user, not via sudo."; \
		echo "wtree handles privilege escalation internally when needed."; \
		exit 1; \
	fi


.PHONY: build-wtree
build-wtree:
	@mkdir -p "$(CURDIR)/.makefiles/tools"
	@cd "$(CURDIR)/../.." && go build -o "$(CURDIR)/.makefiles/tools/wtree-dev" ./cmd/wtree

.PHONY: server
server:
	go run . --port $(WTREE_PORT) --name $(SERVER_NAME)

.PHONY: route-up
route-up: ensure-non-root build-wtree certs
	@out_file="$$(mktemp)"; \
	if $(MAKE) wtree up \
		WTREE_PORT=$(WTREE_PORT) \
		WTREE_SLUG=$(WTREE_SLUG) \
		WTREE_CERT_FILE="$(WTREE_CERT_FILE)" \
		WTREE_KEY_FILE="$(WTREE_KEY_FILE)" \
		WTREE_SELINUX_RELABEL=$(WTREE_SELINUX_RELABEL) >"$$out_file" 2>&1; then \
		cat "$$out_file"; \
		rm -f "$$out_file"; \
	else \
		cat "$$out_file"; \
		echo; \
		if grep -q 'is already active; use --slug <value>' "$$out_file"; then \
			echo "route-up failed: slug '$${WTREE_SLUG}' is already active."; \
			echo "Try one of:"; \
			echo "  1) make route-down WTREE_SLUG=$${WTREE_SLUG}"; \
			echo "  2) make route-up WTREE_SLUG=<new-slug>"; \
		else \
			echo "route-up failed. Check proxy status: make route-status"; \
		fi; \
		rm -f "$$out_file"; \
		exit 1; \
	fi

.PHONY: route-down
route-down: ensure-non-root build-wtree
	$(MAKE) wtree down WTREE_SLUG=$(WTREE_SLUG)

.PHONY: route-status
route-status: ensure-non-root build-wtree
	$(MAKE) wtree status