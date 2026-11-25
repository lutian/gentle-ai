const form = document.getElementById("add-form");
const input = document.getElementById("name");
const list = document.getElementById("names");

form.addEventListener("submit", (event) => {
  event.preventDefault();
  const item = document.createElement("li");
  item.textContent = input.value;
  list.prepend(item);
  input.value = "";
});
