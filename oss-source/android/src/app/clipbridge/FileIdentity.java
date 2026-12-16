package app.clipbridge;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import java.util.Locale;
import org.json.JSONObject;

/**
 * Independent installation/profile key for file consent. Generated only
 * after verifying the selected desktop TLS certificate. Never exported;
 * this credential is not a clipboard, group or private mesh authorization.
 */
final class FileIdentity implements Wire.PhoneProof {
    private static final String PREFIX="clipbridge-file-receive-v1-";
    private final String alias;
    FileIdentity(String epoch) {
        alias=epoch==null || epoch.isEmpty()?null:PREFIX+epoch;
    }
    static String display(String pin) {
        if(pin==null || pin.length()!=64) return "";
        return (pin.substring(0,4)+" "+pin.substring(4,8)+" "+pin.substring(8,12)+" "+pin.substring(12,16))
            .toUpperCase(Locale.ROOT);
    }
    static void remove(String epoch) {
        if(epoch==null || epoch.isEmpty()) return;
        try {
            KeyStore ks=KeyStore.getInstance("AndroidKeyStore"); ks.load(null);
            ks.deleteEntry(PREFIX+epoch);
        } catch(Exception ignored) {} // The next pairing always has a new, unrelated alias.
    }
    @Override public String sign(String desktopPin,String nonce,JSONObject response) throws Exception {
        if(alias==null || !nonce.matches("[a-f0-9]{64}") || !desktopPin.matches("[a-f0-9]{64}"))
            throw new GeneralSecurityException();
        KeyStore ks=KeyStore.getInstance("AndroidKeyStore"); ks.load(null);
        if(!ks.containsAlias(alias)) {
            KeyPairGenerator generator=KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC,"AndroidKeyStore");
            generator.initialize(new KeyGenParameterSpec.Builder(alias,KeyProperties.PURPOSE_SIGN|KeyProperties.PURPOSE_VERIFY)
                .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1"))
                .setDigests(KeyProperties.DIGEST_SHA256).build());
            generator.generateKeyPair();
        }
        byte[] der=ks.getCertificate(alias).getPublicKey().getEncoded();
        String pin=Wire.hex(MessageDigest.getInstance("SHA-256").digest(der));
        String input="ClipBridge.FileReceive.Device.1\n"+desktopPin+"\n"+nonce+"\n"+pin;
        Signature signature=Signature.getInstance("SHA256withECDSA");
        signature.initSign((PrivateKey)ks.getKey(alias,null));
        signature.update(input.getBytes(StandardCharsets.US_ASCII));
        byte[] signed=signature.sign();
        response.put("fileKey",Base64.getEncoder().encodeToString(der));
        response.put("fileSignature",Base64.getEncoder().encodeToString(signed));
        return pin;
    }
}
