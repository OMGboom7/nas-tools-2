.PHONY: backend-dev backend-test backend-build db-build frontend-install frontend-dev frontend-build production-build production-up production-down go-only-build python-exit-status python-exit-enforce

backend-dev:
	@root="$$PWD"; cd backend && \
		NASTOOL_GO_ADDRESS="$${NASTOOL_GO_ADDRESS:-:3001}" \
		NASTOOL_CONFIG="$${NASTOOL_CONFIG:-$$root/.nastool-dev/config.yaml}" \
		NASTOOL_SITE_CATALOG="$${NASTOOL_SITE_CATALOG:-$$root/web/backend/user.sites.bin}" \
		NASTOOL_DEFAULT_CATEGORY="$${NASTOOL_DEFAULT_CATEGORY:-$$root/config/default-category.yaml}" \
		NASTOOL_INIT_SQL_DIR="$${NASTOOL_INIT_SQL_DIR:-$$root/scripts/sqls}" \
		go run -ldflags="-X main.releaseVersion=v$$(cat ../VERSION)" ./cmd/server

backend-test:
	cd backend && go test ./...

backend-build:
	cd backend && mkdir -p bin && go build -ldflags="-X main.releaseVersion=v$$(cat ../VERSION)" -o bin/nas-tools-go ./cmd/server

db-build:
	cd backend && mkdir -p bin && go build -trimpath -o bin/ ./cmd/nas-tools-db

frontend-install:
	cd frontend && npm install

frontend-dev:
	cd frontend && npm run dev

frontend-build:
	cd frontend && npm run build

production-build:
	docker build -f docker/Dockerfile -t nas-tools:react-go .

production-up:
	docker compose -f docker/compose.react-go.yml up -d --build

production-down:
	docker compose -f docker/compose.react-go.yml down

go-only-build:
	docker build -f docker/Dockerfile -t nas-tools:go-only-candidate .

python-exit-status:
	./scripts/check-python-exit.sh

python-exit-enforce:
	./scripts/check-python-exit.sh --enforce
