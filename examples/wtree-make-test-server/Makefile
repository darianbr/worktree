WTREE_PORT ?= 3001
WTREE_SLUG ?= wtree-example
SERVER_NAME ?= example
WTREE_CERT_DIR ?= $(CURDIR)/.certs
WTREE_CERT_FILE ?= $(WTREE_CERT_DIR)/fullchain.pem
WTREE_KEY_FILE ?= $(WTREE_CERT_DIR)/privkey.pem
WTREE_SELINUX_RELABEL ?= 1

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

.PHONY: server
server:
	go run . --port $(WTREE_PORT) --name $(SERVER_NAME)

.PHONY: route-up
route-up: certs
	$(MAKE) wtree up \
		WTREE_PORT=$(WTREE_PORT) \
		WTREE_SLUG=$(WTREE_SLUG) \
		WTREE_CERT_FILE="$(WTREE_CERT_FILE)" \
		WTREE_KEY_FILE="$(WTREE_KEY_FILE)" \
		WTREE_SELINUX_RELABEL=$(WTREE_SELINUX_RELABEL) || { \
		echo; \
		echo "route-up failed. Common host fixes:"; \
		echo "  1) Ensure port 443 is available"; \
		echo "  2) For rootless Podman on Linux, allow low ports:"; \
		echo "     sudo sysctl -w net.ipv4.ip_unprivileged_port_start=443"; \
		echo "  3) Check proxy status: make route-status"; \
		exit 1; \
	}

.PHONY: route-down
route-down:
	$(MAKE) wtree down WTREE_SLUG=$(WTREE_SLUG)

.PHONY: route-status
route-status:
	$(MAKE) wtree status