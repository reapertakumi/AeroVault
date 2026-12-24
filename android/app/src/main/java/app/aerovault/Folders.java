package app.aerovault;

import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.provider.DocumentsContract;
import android.provider.DocumentsContract.Document;

import java.io.IOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;

/**
 * Other folders of the phone (documents, downloads, a music folder) that
 * the user picked with Android's folder picker. Their files are kept on
 * AeroVault under Phone/<folder name>/, with the folders inside; a file
 * that changes on the phone is uploaded again and replaces the old copy.
 */
final class Folders {
    private Folders() {}

    static final class Item {
        String key, name, dir;
        Uri uri;
        long size, modified;
    }

    /** The name a picked folder is shown with (its last part). */
    static String label(String tree) {
        try {
            String id = DocumentsContract.getTreeDocumentId(Uri.parse(tree));
            String p = id.substring(id.indexOf(':') + 1).replaceAll("/+$", "");
            if (p.isEmpty()) return "Phone storage";
            int i = p.lastIndexOf('/');
            return i >= 0 ? p.substring(i + 1) : p;
        } catch (Exception e) {
            return "Folder";
        }
    }

    /** Every file in the picked folders. Folders no longer allowed or gone are skipped. */
    static List<Item> list(Context c) {
        List<Item> out = new ArrayList<>();
        for (String t : Prefs.trees(c)) {
            try {
                walk(c, Uri.parse(t), out);
            } catch (RuntimeException ignored) { // permission taken back, card removed
            }
        }
        return out;
    }

    private static void walk(Context c, Uri tree, List<Item> out) {
        String base = "/Phone/" + Uploader.safeName(label(tree.toString()));
        Deque<String[]> todo = new ArrayDeque<>(); // {documentId, server dir}
        todo.add(new String[]{DocumentsContract.getTreeDocumentId(tree), base});
        String[] cols = {Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
                Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED};
        while (!todo.isEmpty()) {
            String[] d = todo.poll();
            Uri kids = DocumentsContract.buildChildDocumentsUriUsingTree(tree, d[0]);
            try (Cursor cur = c.getContentResolver().query(kids, cols, null, null, null)) {
                if (cur == null) continue;
                while (cur.moveToNext()) {
                    String id = cur.getString(0), name = cur.getString(1), mime = cur.getString(2);
                    if (name == null || name.startsWith(".")) continue; // hidden files and app data
                    if (Document.MIME_TYPE_DIR.equals(mime)) {
                        todo.add(new String[]{id, d[1] + "/" + Uploader.safeName(name)});
                        continue;
                    }
                    Item it = new Item();
                    it.name = name;
                    it.dir = d[1];
                    it.size = cur.isNull(3) ? 0 : cur.getLong(3);
                    it.modified = cur.isNull(4) ? 0 : cur.getLong(4);
                    it.uri = DocumentsContract.buildDocumentUriUsingTree(tree, id);
                    // a new size or date makes a new key: the file is sent again
                    it.key = "d" + tree + "|" + id + "|" + it.size + "|" + it.modified;
                    if (it.size > 0) out.add(it);
                }
            }
        }
    }

    /** Uploads one file; returns its path on the server, or null when it is gone. */
    static String upload(Context c, Uploader up, Item it) throws Uploader.Offline, Uploader.Stop, Uploader.Skip {
        try {
            return up.upload(it.dir, it.name, it.size, it.modified, () -> c.getContentResolver().openInputStream(it.uri), true);
        } catch (java.io.FileNotFoundException | SecurityException e) {
            return null;
        } catch (Uploader.Skip e) {
            throw e;
        } catch (IOException e) {
            throw new Uploader.Offline(e);
        }
    }
}
