schema = db/schema.sql

# 開発用ビルド
build: model.build
	$(MAKE) build.bin

# CI用ビルド
build.ci:
	$(MAKE) build.bin

# 共通ビルド処理
build.bin:
	CGO_ENABLED=0 go build -ldflags="-s -w" -mod=readonly -trimpath -o bin/server ./cmd/server

start:
	./bin/server

dev:
	air -c .air.toml

clean:
	rm -rf bin tmp

schema.update:
	make migrate model.build

model.build: $(schema) db/query.sql db/racing.sql $(wildcard db/queries/*.sql)
	sqlc generate

migrate: $(schema)
	@set -e; plan=$$(mktemp); trap 'rm -f "$$plan"' EXIT; \
	  mysqldef -h $(DBHOST) sfs -u ${DBUSER} -p ${DBPASSWORD} --dry-run < $< > "$$plan"; \
	  if grep -Eiq '^([[:space:]]*ALTER[[:space:]]+TABLE)[[:space:]]+`?racing_tickets(`|[[:space:]])' "$$plan"; then \
	    printf '%s\n' 'Existing racing_tickets requires the staged migration in docs/racing/operations.md.' >&2; \
	    exit 1; \
	  fi; \
	  mysqldef -h $(DBHOST) sfs -u ${DBUSER} -p ${DBPASSWORD} < $<

migrate.dry:
	mysqldef -h $(DBHOST) sfs -u ${DBUSER} -p ${DBPASSWORD} --dry-run < $(schema)

db.console:
	mysql -h $(DBHOST) sfs -u ${DBUSER} -p${DBPASSWORD}

.PHONY: build build.ci build.bin start dev clean migrate.dry db.console
