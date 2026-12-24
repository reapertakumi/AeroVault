package app.aerovault;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.Menu;
import android.view.MenuItem;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.MimeTypeMap;
import android.widget.BaseAdapter;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.TextView;
import android.widget.Toast;

import androidx.core.content.FileProvider;

import java.io.File;
import java.text.DateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;

/** Files kept on this phone: open them without a connection. */
public class OfflineActivity extends Activity {
    private final List<Offline.Item> items = new ArrayList<>();
    private final Handler ui = new Handler(Looper.getMainLooper());
    private final Runnable tick = this::refresh;
    private Adapter adapter;
    private TextView empty;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (getActionBar() != null) getActionBar().setDisplayHomeAsUpEnabled(true);
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        int pad = dp(16);
        empty = new TextView(this);
        empty.setPadding(pad, pad, pad, pad);
        empty.setTextColor(getColor(R.color.muted));
        empty.setText("Nothing kept on this phone yet.\n\nIn AeroVault, open a file's menu (⋮ or long-press) and choose \"Keep on this phone\". It is downloaded, opens without a connection, and is updated when it changes on AeroVault.");
        ListView list = new ListView(this);
        adapter = new Adapter();
        list.setAdapter(adapter);
        list.setDivider(new android.graphics.drawable.ColorDrawable(getColor(R.color.surface)));
        list.setDividerHeight(1);
        list.setOnItemClickListener((p, v, pos, id) -> open(items.get(pos)));
        list.setOnItemLongClickListener((p, v, pos, id) -> {
            ask(items.get(pos));
            return true;
        });
        root.addView(empty);
        root.addView(list, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1));
        setContentView(root);
    }

    @Override
    protected void onResume() {
        super.onResume();
        OfflineWorker.now(this);
        refresh();
    }

    @Override
    protected void onPause() {
        super.onPause();
        ui.removeCallbacks(tick);
    }

    private void refresh() {
        items.clear();
        items.addAll(Offline.list(this));
        empty.setVisibility(items.isEmpty() ? View.VISIBLE : View.GONE);
        adapter.notifyDataSetChanged();
        ui.removeCallbacks(tick);
        ui.postDelayed(tick, 2000); // downloads finish in the background
    }

    @Override
    public boolean onCreateOptionsMenu(Menu m) {
        m.add(0, 1, 0, "Update now").setShowAsAction(MenuItem.SHOW_AS_ACTION_IF_ROOM);
        return true;
    }

    @Override
    public boolean onOptionsItemSelected(MenuItem mi) {
        if (mi.getItemId() == android.R.id.home) {
            finish();
            return true;
        }
        if (mi.getItemId() == 1) {
            OfflineWorker.now(this);
            Toast.makeText(this, "Checking AeroVault for changes…", Toast.LENGTH_SHORT).show();
            return true;
        }
        return super.onOptionsItemSelected(mi);
    }

    private void open(Offline.Item it) {
        File f = it.file(this);
        if (!it.have || !f.exists()) {
            Toast.makeText(this, "Not downloaded yet. " + it.state, Toast.LENGTH_LONG).show();
            return;
        }
        Uri u = FileProvider.getUriForFile(this, getPackageName() + ".files", f);
        String ext = MimeTypeMap.getFileExtensionFromUrl(Uri.encode(f.getName()));
        String type = ext == null ? null : MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext.toLowerCase());
        Intent i = new Intent(Intent.ACTION_VIEW).setDataAndType(u, type == null ? "*/*" : type)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        try {
            startActivity(Intent.createChooser(i, it.name));
        } catch (ActivityNotFoundException e) {
            Toast.makeText(this, "No app on this phone opens this kind of file.", Toast.LENGTH_LONG).show();
        }
    }

    private void ask(Offline.Item it) {
        new AlertDialog.Builder(this)
                .setTitle(it.name)
                .setMessage("Remove it from this phone? It stays on AeroVault.")
                .setPositiveButton("Remove", (d, w) -> {
                    Offline.remove(this, it.path);
                    OfflineWorker.schedule(this);
                    refresh();
                })
                .setNegativeButton("Cancel", null)
                .show();
    }

    private int dp(int v) {
        return (int) (v * getResources().getDisplayMetrics().density);
    }

    private final class Adapter extends BaseAdapter {
        @Override public int getCount() { return items.size(); }
        @Override public Object getItem(int i) { return items.get(i); }
        @Override public long getItemId(int i) { return i; }

        @Override
        public View getView(int i, View v, ViewGroup parent) {
            LinearLayout row;
            TextView title, sub;
            if (v == null) {
                row = new LinearLayout(OfflineActivity.this);
                row.setOrientation(LinearLayout.VERTICAL);
                row.setPadding(dp(16), dp(12), dp(16), dp(12));
                title = new TextView(OfflineActivity.this);
                title.setTextColor(getColor(R.color.text));
                title.setTextSize(16);
                title.setSingleLine();
                sub = new TextView(OfflineActivity.this);
                sub.setTextColor(getColor(R.color.muted));
                sub.setTextSize(13);
                row.addView(title);
                row.addView(sub);
                row.setTag(new TextView[]{title, sub});
            } else {
                row = (LinearLayout) v;
                TextView[] t = (TextView[]) row.getTag();
                title = t[0];
                sub = t[1];
            }
            Offline.Item it = items.get(i);
            title.setText(it.name);
            String info = Offline.parent(it.path);
            if (it.have) {
                info += " · " + Offline.size(it.size);
                if (it.mtime > 0) info += " · " + DateFormat.getDateInstance(DateFormat.MEDIUM).format(new Date(it.mtime * 1000));
            }
            if (it.state != null && !it.state.isEmpty()) info += "\n" + it.state;
            else if (!it.have) info += "\nDownloading…";
            sub.setText(info);
            return row;
        }
    }
}
