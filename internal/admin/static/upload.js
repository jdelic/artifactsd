// File upload with progress (design/09 §4): for each selected file, begin a
// session via the admin's begin-upload endpoint, then PUT the bytes directly to
// the returned capability URL (no further admin auth needed for that PUT).
// Several files may be picked at once (e.g. a batch of photos from a phone's
// library); they are uploaded one after the other and the tree is refreshed
// once at the end. Delegated on document so it keeps working after htmx swaps
// #tree-panel back in.
document.addEventListener("submit", function (event) {
    var form = event.target.closest(".nc-large-upload");
    if (!form) {
        return;
    }
    event.preventDefault();

    var fileInput = form.querySelector('input[type="file"]');
    var files = fileInput ? Array.prototype.slice.call(fileInput.files) : [];
    var status = form.querySelector(".nc-upload-status");
    var progress = form.querySelector(".nc-upload-progress");
    var button = form.querySelector('button[type="submit"]');
    if (files.length === 0) {
        status.textContent = "no file selected";
        return;
    }

    var adminPath = form.dataset.adminPath;
    var collection = form.dataset.collection;
    var dir = form.dataset.dir;
    // Optional destination subfolder (artifactsd-ok0); intermediate folders are
    // created server-side. Only the subdir may add path segments; the filename is
    // used as-is.
    var subdirInput = form.querySelector('input[name="subdir"]');
    var subdir = subdirInput ? subdirInput.value.replace(/^\/+|\/+$/g, "") : "";
    var prefix = dir;
    if (subdir) {
        prefix = prefix ? prefix + "/" + subdir : subdir;
    }
    var names = uniqueNames(files);
    var beginURL = adminPath + "/collections/" + encodeURIComponent(collection) + "/upload/begin";
    var csrfToken = document.querySelector('meta[name="csrf-token"]').content;

    var failures = [];
    button.disabled = true;
    var chain = Promise.resolve();
    files.forEach(function (file, i) {
        chain = chain.then(function () {
            var label = files.length > 1 ? "(" + (i + 1) + "/" + files.length + ") " + names[i] + ": " : "";
            var targetPath = prefix ? prefix + "/" + names[i] : names[i];
            status.textContent = label + "starting...";
            progress.value = 0;
            return uploadOne(beginURL, csrfToken, targetPath, file, progress, function (text) {
                status.textContent = label + text;
            }).catch(function (err) {
                // fetch rejects with a TypeError when the request never got a response.
                var message = err instanceof TypeError ? "error: network error or connection reset" : err.message;
                failures.push(names[i] + ": " + message);
            });
        });
    });
    chain.then(function () {
        progress.hidden = true;
        button.disabled = false;
        var summary;
        if (failures.length === 0) {
            summary = files.length > 1 ? "done: " + files.length + " files uploaded" : "done";
        } else if (files.length === 1) {
            summary = failures[0].slice(names[0].length + 2);
        } else {
            summary = (files.length - failures.length) + " of " + files.length + " files uploaded; failed: " + failures.join("; ");
        }
        status.textContent = summary;
        // The refresh replaces the form; carry the subfolder and the outcome over
        // so the next batch lands in the same place (see the htmx:load handler).
        pendingRestore = { dir: dir, subdir: subdirInput ? subdirInput.value : "", status: summary };
        var treePanel = document.getElementById("tree-panel");
        window.htmx.ajax("GET", window.location.pathname + window.location.search, {
            target: treePanel,
            select: "#tree-panel",
            swap: "outerHTML",
        });
    });
});

// uploadOne begins a session for targetPath and streams file to it.
function uploadOne(beginURL, csrfToken, targetPath, file, progress, setStatus) {
    return fetch(beginURL, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken },
        body: JSON.stringify({ path: targetPath, content_type: file.type }),
    })
        .then(function (res) {
            if (!res.ok) {
                return res.text().then(function (text) {
                    throw new Error(errorMessage(res.status, text, "starting the upload failed"));
                });
            }
            return res.json();
        })
        .then(function (session) {
            progress.hidden = false;
            setStatus("uploading...");
            return putWithProgress(session.upload_url, file, progress);
        });
}

// uniqueNames returns the files' names, suffixing repeats within one batch
// ("image.jpg", "image-2.jpg") so one picked file cannot silently replace
// another picked in the same go. Some phone pickers hand out generic names.
function uniqueNames(files) {
    var seen = {};
    return files.map(function (file) {
        var name = file.name;
        if (!seen[name]) {
            seen[name] = 1;
            return name;
        }
        var dot = name.lastIndexOf(".");
        var stem = dot > 0 ? name.slice(0, dot) : name;
        var ext = dot > 0 ? name.slice(dot) : "";
        var candidate;
        do {
            seen[name] += 1;
            candidate = stem + "-" + seen[name] + ext;
        } while (seen[candidate]);
        seen[candidate] = 1;
        return candidate;
    });
}

// pendingRestore carries the upload form's subfolder and last status across
// the tree refresh that follows an upload. Any other swap of #tree-panel in
// the same folder (deleting a file, say) keeps the subfolder too.
var pendingRestore = null;

document.addEventListener("htmx:beforeSwap", function (event) {
    var form = document.querySelector(".nc-large-upload");
    if (!form || pendingRestore || !event.detail.shouldSwap || !event.detail.target || event.detail.target.id !== "tree-panel") {
        return;
    }
    var subdirInput = form.querySelector('input[name="subdir"]');
    if (subdirInput && subdirInput.value) {
        pendingRestore = { dir: form.dataset.dir, subdir: subdirInput.value, status: "" };
    }
});

// htmx:load fires on newly swapped-in content once it is in the document.
document.addEventListener("htmx:load", function () {
    if (!pendingRestore) {
        return;
    }
    var form = document.querySelector(".nc-large-upload");
    if (!form) {
        return;
    }
    var restore = pendingRestore;
    pendingRestore = null;
    if (form.dataset.dir !== restore.dir) {
        return;
    }
    var subdirInput = form.querySelector('input[name="subdir"]');
    if (subdirInput) {
        subdirInput.value = restore.subdir;
    }
    form.querySelector(".nc-upload-status").textContent = restore.status;
});

// putWithProgress streams file to url via XHR PUT (fetch has no portable
// upload-progress event), resolving once the server returns 2xx.
function putWithProgress(url, file, progress) {
    return new Promise(function (resolve, reject) {
        var xhr = new XMLHttpRequest();
        xhr.open("PUT", url);
        if (file.type) {
            xhr.setRequestHeader("Content-Type", file.type);
        }
        xhr.upload.onprogress = function (e) {
            if (e.lengthComputable) {
                progress.value = Math.round((e.loaded / e.total) * 100);
            }
        };
        xhr.onload = function () {
            if (xhr.status >= 200 && xhr.status < 300) {
                resolve();
            } else {
                reject(new Error(errorMessage(xhr.status, xhr.responseText, "upload failed")));
            }
        };
        xhr.onerror = function () {
            reject(new Error("error: upload failed (network error or connection reset)"));
        };
        xhr.send(file);
    });
}

// errorMessage turns a failed response into a status line. It understands the
// admin's {"error": "..."} and the management API's {"error": {"message": ...}}
// bodies, and falls back to the first line of a plain-text body (the CSRF gate,
// http.Error). HTML bodies, typically a reverse proxy's error page, are not
// echoed; only the status is shown for those.
function errorMessage(status, text, fallback) {
    var message = "";
    try {
        var body = JSON.parse(text);
        var err = body && body.error;
        message = typeof err === "string" ? err : (err && err.message) || "";
    } catch (e) {
        message = (text || "").trim().split("\n")[0];
        if (message.charAt(0) === "<") {
            message = "";
        }
    }
    if (status === 413 && !message) {
        message = "file too large for the server or a proxy in front of it";
    }
    return "error (" + status + "): " + (message || fallback);
}
