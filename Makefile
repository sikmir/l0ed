PREFIX = /usr/local
MANPREFIX = $(PREFIX)/share/man

l0ed: *.go
	go build -trimpath -ldflags '-s -w' -o $@

test:
	go vet ./...
	go test ./...

install: l0ed
	install -Dm755 l0ed $(DESTDIR)$(PREFIX)/bin/l0ed
	install -Dm644 l0ed.1 $(DESTDIR)$(MANPREFIX)/man1/l0ed.1

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/l0ed $(DESTDIR)$(MANPREFIX)/man1/l0ed.1

clean:
	rm -f l0ed

.PHONY: test install uninstall clean
