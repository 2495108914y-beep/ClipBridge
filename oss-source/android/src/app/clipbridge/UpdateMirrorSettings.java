package app.clipbridge;

import android.content.*;

/** User-entered optional endpoint, never a new verifier key or a rollback scope. */
final class UpdateMirrorSettings {
    private static final String STORED="mirrorBase", PREFER="preferMirror";
    final String base;
    final boolean prefer;
    private UpdateMirrorSettings(String b,boolean p){ base=b;prefer=p && !b.isEmpty(); }
    private static SharedPreferences prefs(Context c) {
        return c.getSharedPreferences("update-mirror-v1",Context.MODE_PRIVATE);
    }
    static UpdateMirrorSettings read(Context c) {
        SharedPreferences p=prefs(c);
        return new UpdateMirrorSettings(p.getString(STORED,""),p.getBoolean(PREFER,false));
    }
    static boolean write(Context c,String base,boolean prefer) {
        return prefs(c).edit().putString(STORED,base).putBoolean(PREFER,prefer && !base.isEmpty()).commit();
    }
}
