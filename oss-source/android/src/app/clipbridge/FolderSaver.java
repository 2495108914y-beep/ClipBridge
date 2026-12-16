package app.clipbridge;

import android.content.*;
import android.database.Cursor;
import android.net.Uri;
import android.provider.DocumentsContract;
import android.provider.DocumentsContract.Document;
import java.io.IOException;
import java.util.Locale;
import java.util.UUID;

/** SAF-only file placement; creates a new document and never opens an existing one for overwrite. */
final class FolderSaver {
    private static final String KEY="documentTree";
    private static final int FLAGS=Intent.FLAG_GRANT_READ_URI_PERMISSION|Intent.FLAG_GRANT_WRITE_URI_PERMISSION;
    private FolderSaver(){}
    static Uri selected(Context c) {
        String raw=Preferences.store(c).getString(KEY,null);
        if(raw==null) return null;
        Uri uri=Uri.parse(raw);
        for(UriPermission p:c.getContentResolver().getPersistedUriPermissions())
            if(uri.equals(p.getUri()) && p.isReadPermission() && p.isWritePermission()) return uri;
        return null;
    }
    static boolean remember(Context c,Uri tree,int grant) {
        Uri prior=selected(c);
        if(tree==null || !DocumentsContract.isTreeUri(tree) || (grant&FLAGS)!=FLAGS) return false;
        try {
            c.getContentResolver().takePersistableUriPermission(tree,FLAGS);
            SharedPreferences.Editor change=Preferences.store(c).edit().putString(KEY,tree.toString());
            if(!tree.equals(prior)) AutoReceive.clearWith(c,change);
            if(!change.commit()) {
                if(!tree.equals(prior)) release(c,tree);
                return false;
            }
            if(prior!=null && !prior.equals(tree)) release(c,prior);
            return true;
        } catch(RuntimeException e) { return false; }
    }
    static void clear(Context c) {
        Uri prior=selected(c);
        SharedPreferences.Editor change=Preferences.store(c).edit().remove(KEY);
        AutoReceive.clearWith(c,change);
        if(change.commit() && prior!=null) release(c,prior);
    }
    private static void release(Context c,Uri uri) {
        try { c.getContentResolver().releasePersistableUriPermission(uri,FLAGS); } catch(Exception ignored){}
    }
    static boolean supportsCreate(Context c,Uri tree) {
        try {
            if(!AutoReceive.local(tree) || !tree.equals(selected(c))) return false;
            Uri dir=DocumentsContract.buildDocumentUriUsingTree(tree,DocumentsContract.getTreeDocumentId(tree));
            try(Cursor cursor=c.getContentResolver().query(dir,new String[]{Document.COLUMN_FLAGS,Document.COLUMN_MIME_TYPE},null,null,null)) {
                return cursor!=null && cursor.moveToFirst() &&
                    Document.MIME_TYPE_DIR.equals(cursor.getString(1)) &&
                    (cursor.getLong(0)&Document.FLAG_DIR_SUPPORTS_CREATE)!=0;
            }
        } catch(Exception unavailable) {return false;}
    }
    static Uri openUnique(Context c,Uri tree,String name) throws Exception {
        if(!tree.equals(selected(c)) || !FileWire.validName(name)) throw new IOException();
        ContentResolver r=c.getContentResolver();
        String docId=DocumentsContract.getTreeDocumentId(tree);
        Uri dir=DocumentsContract.buildDocumentUriUsingTree(tree,docId);
        Uri children=DocumentsContract.buildChildDocumentsUriUsingTree(tree,docId);
        boolean conflict=false;
        try(Cursor rows=r.query(children,new String[]{Document.COLUMN_DISPLAY_NAME},null,null,null)) {
            if(rows==null) throw new IOException();
            while(rows.moveToNext()) {
                String item=rows.getString(0);
                if(item!=null && item.equalsIgnoreCase(name)) { conflict=true; break; }
            }
        }
        String filename=name;
        if(conflict) {
            int pos=name.lastIndexOf('.');
            if(pos<1 || name.length()-pos>25) pos=name.length();
            String ext=name.substring(pos);
            String base=name.substring(0,pos), tail=" ("+UUID.randomUUID().toString().substring(0,8)+")"+ext;
            while(!FileWire.validName(base+tail) && !base.isEmpty())
                base=base.substring(0,base.offsetByCodePoints(base.length(),-1));
            filename=base+tail;
        }
        String mime="application/octet-stream";
        int dot=filename.lastIndexOf('.');
        if(dot>0 && dot+1<filename.length()) {
            String guess=android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(filename.substring(dot+1).toLowerCase(Locale.ROOT));
            if(guess!=null) mime=guess;
        }
        Uri doc=DocumentsContract.createDocument(r,dir,mime,filename);
        if(doc==null || doc.equals(dir)) throw new IOException();
        return doc;
    }
    static void discardCreated(Context c,Uri doc) {
        try { DocumentsContract.deleteDocument(c.getContentResolver(),doc); } catch(Exception ignored){}
    }
}
