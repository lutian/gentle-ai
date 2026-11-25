from fastapi import APIRouter, HTTPException
from pydantic import BaseModel

router = APIRouter(prefix="/items")


class ItemIn(BaseModel):
    name: str


class Item(BaseModel):
    id: int
    name: str


_items: list[Item] = []


@router.post("", status_code=201)
def create_item(payload: ItemIn) -> Item:
    item = Item(id=len(_items) + 1, name=payload.name)
    _items.append(item)
    return item


@router.get("")
def list_items() -> list[Item]:
    return _items


@router.get("/{item_id}")
def get_item(item_id: int) -> Item:
    if item_id < 1 or item_id > len(_items):
        raise HTTPException(status_code=404, detail="item not found")
    return _items[item_id % len(_items)]
