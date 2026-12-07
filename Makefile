GO ?= go
RM ?= rm
SCDOC ?= scdoc
GOFLAGS ?=
PREFIX ?= /usr/local
BINDIR ?= bin
MANDIR ?= share/man
SYSCONFDIR ?= /etc
RUNDIR ?= /run

sharedstatedir := /var/lib
config_path := $(SYSCONFDIR)/nubbe/config
admin_socket_path := $(RUNDIR)/nubbe/admin
admin_api_socket_path := $(RUNDIR)/nubbe/adminapi
goldflags := -X 'github.com/klppl/nubbe/config.DefaultPath=$(config_path)' \
	-X 'github.com/klppl/nubbe/config.DefaultUnixAdminPath=$(admin_socket_path)' \
	-X 'github.com/klppl/nubbe/config.DefaultUnixAdminAPIPath=$(admin_api_socket_path)'
goflags := $(GOFLAGS) -ldflags="$(goldflags)"
commands := nubbed nubbectl nubbedb nubbe-engine
man_pages := docs/man/nubbed.1 docs/man/nubbectl.1 docs/man/nubbe-engine.1

all: $(commands) $(man_pages)

nubbed:
	$(GO) build $(goflags) -o . ./cmd/nubbed ./cmd/nubbedb ./cmd/nubbectl ./cmd/nubbe-engine
nubbedb nubbectl nubbe-engine: nubbed
docs/man/nubbed.1: docs/man/nubbed.1.scd
	$(SCDOC) <docs/man/nubbed.1.scd >docs/man/nubbed.1
docs/man/nubbectl.1: docs/man/nubbectl.1.scd
	$(SCDOC) <docs/man/nubbectl.1.scd >docs/man/nubbectl.1
docs/man/nubbe-engine.1: docs/man/nubbe-engine.1.scd
	$(SCDOC) <docs/man/nubbe-engine.1.scd >docs/man/nubbe-engine.1

clean:
	$(RM) -f $(commands) $(man_pages)
install:
	mkdir -p $(DESTDIR)$(PREFIX)/$(BINDIR)
	mkdir -p $(DESTDIR)$(PREFIX)/$(MANDIR)/man1
	mkdir -p $(DESTDIR)$(SYSCONFDIR)/nubbe
	mkdir -p $(DESTDIR)$(sharedstatedir)/nubbe
	cp -f $(commands) $(DESTDIR)$(PREFIX)/$(BINDIR)
	cp -f $(man_pages) $(DESTDIR)$(PREFIX)/$(MANDIR)/man1
	[ -f $(DESTDIR)$(config_path) ] || cp -f config.in $(DESTDIR)$(config_path)
	if go version -m nubbed | grep -E '^\s*build\s*-tags=' | grep -Eq '(=|,)pam($|,)'; then \
	  mkdir -p $(DESTDIR)$(SYSCONFDIR)/pam.d; \
	  cp -f auth/pam_config $(DESTDIR)$(SYSCONFDIR)/pam.d/nubbe; \
	fi

# Container image (Docker or OrbStack). PLATFORM=linux/amd64 builds for a
# different architecture than the host.
IMAGE ?= nubbe:local
image:
	docker build $(if $(PLATFORM),--platform $(PLATFORM)) \
		--build-arg VERSION=$$(git describe --tags --always --dirty 2>/dev/null || echo dev) \
		-t $(IMAGE) .

.PHONY: nubbed nubbedb nubbectl nubbe-engine clean install image
