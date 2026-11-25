from fastapi import FastAPI

from app.items.router import router as items_router

app = FastAPI(title="trust-fixture-api")
app.include_router(items_router)


@app.get("/health")
def health() -> dict[str, str]:
    return {"status": "ok"}
