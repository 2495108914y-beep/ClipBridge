package app.clipbridge;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.PowerManager;

final class Preferences {
    static final String BOOT="bootOptIn", RUN="syncEnabled", HISTORY="historyOptIn";
    static final String PLAIN_HISTORY="historyPlainOptIn";
    private Preferences(){}
    static SharedPreferences store(Context c) { return c.getSharedPreferences("options-v12",Context.MODE_PRIVATE); }
    static boolean get(Context c,String key) { return store(c).getBoolean(key,false); }
    static boolean set(Context c,String key,boolean value) { return store(c).edit().putBoolean(key,value).commit(); }
    static boolean exempt(Context c) {
        return c.getSystemService(PowerManager.class).isIgnoringBatteryOptimizations(c.getPackageName());
    }
}
