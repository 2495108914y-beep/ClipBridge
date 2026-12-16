package app.clipbridge;

import android.content.*;
import android.database.Cursor;
import android.database.sqlite.*;
import java.security.Key;
import java.security.KeyStore;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicLong;
import javax.crypto.SecretKey;

/** Legacy ciphertext is a separate archive. Only new opted-in text enters the local plaintext DB. */
final class HistoryStore extends SQLiteOpenHelper {
    static final int MAX=200, PAGE=25;
    private static final String ALIAS="clipbridge-history-aes-v1", ARCHIVE="local-history-v1.db";
    private static final String PLAIN_DB="local-history-plain-v1.db";
    private static final ThreadPoolExecutor IO=new ThreadPoolExecutor(1,1,0L,TimeUnit.SECONDS,
        new ArrayBlockingQueue<>(80),r->new Thread(r,"History"));
    private static HistoryStore instance;
    private final Context context;
    private final PlainDb plain;
    private final AtomicLong plainGeneration=new AtomicLong();
    private HistoryStore(Context c) { super(c,ARCHIVE,null,1); context=c; plain=new PlainDb(c); }
    private static final class PlainDb extends SQLiteOpenHelper {
        PlainDb(Context c) { super(c,PLAIN_DB,null,1); }
        @Override public void onConfigure(SQLiteDatabase db) {
            try(Cursor pragma=db.rawQuery("PRAGMA secure_delete=ON",null)) { pragma.moveToFirst(); }
            db.setMaximumSize(24L*1024*1024);
        }
        @Override public void onCreate(SQLiteDatabase db) {
            db.execSQL("CREATE TABLE history (id INTEGER PRIMARY KEY AUTOINCREMENT, t INTEGER NOT NULL, text TEXT NOT NULL)");
        }
        @Override public void onUpgrade(SQLiteDatabase db,int from,int to) {}
    }
    static synchronized HistoryStore get(Context c) {
        if(instance==null) {
            HistoryStore created=new HistoryStore(c.getApplicationContext());
            instance=created;
            // No implicit cleanup on launch: missing preferences can follow a rollback.
        }
        return instance;
    }
    @Override public void onCreate(SQLiteDatabase db) {
        db.execSQL("CREATE TABLE history (id INTEGER PRIMARY KEY AUTOINCREMENT, blob BLOB NOT NULL)");
    }
    @Override public void onUpgrade(SQLiteDatabase db,int from,int to) {}
    private static KeyStore keystore() throws Exception {
        KeyStore k=KeyStore.getInstance("AndroidKeyStore"); k.load(null); return k;
    }
    private static SecretKey archiveKey() throws Exception {
        Key k=keystore().getKey(ALIAS,null);
        return k instanceof SecretKey?(SecretKey)k:null;
    }
    private static void enqueue(Runnable r,Runnable rejected) {
        try { IO.execute(r); } catch(RejectedExecutionException e) { if(rejected!=null) rejected.run(); }
    }
    private boolean plainEnabled() { return Preferences.get(context,Preferences.PLAIN_HISTORY); }
    private boolean exists(String name) { return context.getDatabasePath(name).isFile(); }
    void log(String text) {
        if(!plainEnabled() || !HistoryPolicy.save(text)) return;
        long now=System.currentTimeMillis(), generation=plainGeneration.get();
        enqueue(()->{
            if(!plainEnabled() || generation!=plainGeneration.get()) return;
            try {
                SQLiteDatabase db=plain.getWritableDatabase();
                db.beginTransaction();
                try {
                    boolean repeated;
                    try(Cursor cursor=db.rawQuery("SELECT text FROM history ORDER BY id DESC LIMIT 1",null)) {
                        repeated=cursor.moveToFirst() && text.equals(cursor.getString(0));
                    }
                    if(!repeated && plainEnabled() && generation==plainGeneration.get()) {
                        ContentValues v=new ContentValues();
                        v.put("t",now); v.put("text",text);
                        db.insertOrThrow("history",null,v);
                        db.execSQL("DELETE FROM history WHERE id NOT IN (SELECT id FROM history ORDER BY id DESC LIMIT "+MAX+")");
                    }
                    db.setTransactionSuccessful();
                } finally { db.endTransaction(); }
            } catch(Exception ignored) { /* no clipboard content in platform logs */ }
        },null);
    }
    static final class Row {
        final long id,time; final String text;
        Row(long id,HistoryCipher.Entry e,boolean preview) {
            this.id=id; time=e.time;
            if(preview && e.text.length()>92) {
                int n=Math.min(e.text.codePointCount(0,e.text.length()),92);
                text=e.text.substring(0,e.text.offsetByCodePoints(0,n))+"…";
            } else text=e.text;
        }
    }
    interface Rows { void accept(List<Row> rows); }
    interface Text { void accept(String value); }
    interface Done { void accept(boolean ok); }
    void page(int index,Rows result) {
        if(index<0 || index>=MAX/PAGE) { result.accept(Collections.emptyList()); return; }
        enqueue(()->{
            ArrayList<Row> out=new ArrayList<>();
            if(!exists(ARCHIVE)) { result.accept(out); return; }
            try {
                SecretKey k=archiveKey();
                if(k==null) { result.accept(null); return; }
                try(Cursor c=getReadableDatabase().rawQuery("SELECT id, blob FROM history ORDER BY id DESC LIMIT ? OFFSET ?",
                    new String[]{""+PAGE,""+(PAGE*index)})) {
                    while(c.moveToNext()) try { out.add(new Row(c.getLong(0),HistoryCipher.open(k,c.getBlob(1)),true)); }
                    catch(Exception ignored){}
                }
                result.accept(out);
            } catch(Exception e) { result.accept(null); }
        },()->result.accept(null));
    }
    void restore(long id,Text result) {
        enqueue(()->{
            String value=null;
            if(exists(ARCHIVE)) try {
                SecretKey k=archiveKey();
                if(k!=null) try(Cursor c=getReadableDatabase().rawQuery("SELECT blob FROM history WHERE id=?",new String[]{""+id})) {
                    if(c.moveToFirst()) value=HistoryCipher.open(k,c.getBlob(0)).text;
                }
            } catch(Exception ignored){}
            result.accept(value);
        },()->result.accept(null));
    }
    private boolean deleteDatabase(String name) {
        java.io.File db=context.getDatabasePath(name);
        if(!context.deleteDatabase(name) && db.exists()) return false;
        for(String suffix:new String[]{"-journal","-wal","-shm"})
            if(new java.io.File(db.getPath()+suffix).exists()) return false;
        return !db.exists();
    }
    void plainPage(int index,Rows result) {
        if(index<0 || index>=MAX/PAGE) { result.accept(Collections.emptyList()); return; }
        enqueue(()->{
            ArrayList<Row> out=new ArrayList<>();
            if(!plainEnabled() || !exists(PLAIN_DB)) { result.accept(out); return; }
            try(Cursor c=plain.getReadableDatabase().rawQuery(
                    "SELECT id,t,substr(text,1,93) FROM history ORDER BY id DESC LIMIT ? OFFSET ?",
                    new String[]{""+PAGE,""+(PAGE*index)})) {
                while(c.moveToNext()) out.add(new Row(c.getLong(0),new HistoryCipher.Entry(c.getLong(1),c.getString(2)),true));
                result.accept(out);
            } catch(Exception e) { result.accept(null); }
        },()->result.accept(null));
    }
    void plainRestore(long id,Text result) {
        enqueue(()->{
            String value=null;
            if(plainEnabled() && id>0 && exists(PLAIN_DB)) try(Cursor c=plain.getReadableDatabase().rawQuery(
                    "SELECT text FROM history WHERE id=? AND length(CAST(text AS BLOB))<=65536",new String[]{""+id})) {
                if(c.moveToFirst()) {
                    String text=c.getString(0);
                    if(plainEnabled() && HistoryPolicy.save(text)) value=text;
                }
            } catch(Exception ignored){}
            result.accept(value);
        },()->result.accept(null));
    }
    void plainRemove(long id,Done result) {
        enqueue(()->{
            try { result.accept(id>0 && exists(PLAIN_DB) && plain.getWritableDatabase().delete("history","id=?",new String[]{""+id})==1); }
            catch(Exception e) { result.accept(false); }
        },()->result.accept(false));
    }
    private boolean deletePlainDb() {
        plain.close();
        return deleteDatabase(PLAIN_DB);
    }
    void plainErase(Done result) {
        plainGeneration.incrementAndGet();
        enqueue(()->{
            boolean ok=false;
            try { ok=deletePlainDb(); } catch(Exception ignored){}
            result.accept(ok);
        },()->result.accept(false));
    }
}
