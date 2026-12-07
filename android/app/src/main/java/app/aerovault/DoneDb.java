package app.aerovault;

import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.database.sqlite.SQLiteOpenHelper;

/** Which photos and videos are already on AeroVault. */
final class DoneDb extends SQLiteOpenHelper {
    DoneDb(Context c) {
        super(c, "backup.db", null, 1);
    }

    @Override
    public void onCreate(SQLiteDatabase db) {
        db.execSQL("CREATE TABLE done(key TEXT PRIMARY KEY, path TEXT NOT NULL, at INTEGER NOT NULL)");
    }

    @Override
    public void onUpgrade(SQLiteDatabase db, int from, int to) {}

    boolean has(String key) {
        try (Cursor c = getReadableDatabase().rawQuery("SELECT 1 FROM done WHERE key=?", new String[]{key})) {
            return c.moveToFirst();
        }
    }

    void add(String key, String path) {
        ContentValues v = new ContentValues();
        v.put("key", key);
        v.put("path", path);
        v.put("at", System.currentTimeMillis() / 1000);
        getWritableDatabase().insertWithOnConflict("done", null, v, SQLiteDatabase.CONFLICT_REPLACE);
    }

    long count() {
        try (Cursor c = getReadableDatabase().rawQuery("SELECT COUNT(*) FROM done", null)) {
            return c.moveToFirst() ? c.getLong(0) : 0;
        }
    }

    void clear() {
        getWritableDatabase().delete("done", null, null);
    }
}
