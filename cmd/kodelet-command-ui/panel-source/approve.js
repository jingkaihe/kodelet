const selected = document.querySelector("[data-linked] button");
if (!selected) throw new Error("No linked review selected");
selected.click();
return { linked: await kodelet.linkedItem(), remaining: document.querySelector("#count").textContent };
