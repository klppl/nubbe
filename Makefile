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
commands := nubbed nubbectl nubbedb
man_pages := doc/nubbed.1 doc/nubbectl.1

all: $(commands) $(man_pages)

nubbed:
	$(GO) build $(goflags) -o . ./cmd/nubbed ./cmd/nubbedb ./cmd/nubbectl
nubbedb nubbectl: nubbed
doc/nubbed.1: doc/nubbed.1.scd
	$(SCDOC) <doc/nubbed.1.scd >doc/nubbed.1
doc/nubbectl.1: doc/nubbectl.1.scd
	$(SCDOC) <doc/nubbectl.1.scd >doc/nubbectl.1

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

.PHONY: nubbed nubbedb nubbectl clean install
