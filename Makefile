schema = db/schema.sql

# 開発用ビルド
build: model.build
	$(MAKE) build.bin

# CI用ビルド
build.ci: verify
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

model.build: $(schema) db/query.sql db/racing.sql
	sqlc generate

migrate: $(schema)
	mysqldef -h $(DBHOST) sfs -u ${DBUSER} -p ${DBPASSWORD} < $<

migrate.dry:
	mysqldef -h $(DBHOST) sfs -u ${DBUSER} -p ${DBPASSWORD} --dry-run < $(schema)

db.console:
	mysql -h $(DBHOST) sfs -u ${DBUSER} -p${DBPASSWORD}

.PHONY: build build.ci build.bin start dev clean migrate.dry db.console
