package app.clipbridge;

import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/** Versioned AES-GCM envelope: v1 | 12-byte IV | encrypted (time + UTF-8 text) and tag. */
final class HistoryCipher {
    private static final byte[] AAD="ClipBridge history v1".getBytes(StandardCharsets.UTF_8);
    static byte[] seal(SecretKey key,long time,String text) throws GeneralSecurityException {
        byte[] raw=text.getBytes(StandardCharsets.UTF_8);
        byte[] clear=ByteBuffer.allocate(8+raw.length).putLong(time).put(raw).array();
        Arrays.fill(raw,(byte)0);
        try {
            Cipher c=Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.ENCRYPT_MODE,key); c.updateAAD(AAD);
            byte[] box=c.doFinal(clear), iv=c.getIV();
            if(iv.length!=12) throw new GeneralSecurityException();
            return ByteBuffer.allocate(13+box.length).put((byte)1).put(iv).put(box).array();
        } finally { Arrays.fill(clear,(byte)0); }
    }
    static Entry open(SecretKey key,byte[] bytes) throws GeneralSecurityException {
        if(bytes==null || bytes.length<37 || bytes.length>65536+37 || bytes[0]!=1)
            throw new GeneralSecurityException();
        Cipher c=Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.DECRYPT_MODE,key,new GCMParameterSpec(128,bytes,1,12)); c.updateAAD(AAD);
        byte[] clear=c.doFinal(bytes,13,bytes.length-13);
        try {
            long t=ByteBuffer.wrap(clear).getLong();
            return new Entry(t,new String(clear,8,clear.length-8,StandardCharsets.UTF_8));
        } finally { Arrays.fill(clear,(byte)0); }
    }
    static final class Entry {
        final long time;
        final String text;
        Entry(long t,String s) { time=t; text=s; }
    }
}
