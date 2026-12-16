package app.clipbridge;

import java.util.Locale;

/** Best-effort local privacy filter; does not change the transfer protocol. */
final class HistoryPolicy {
    private static final String[] MARKERS={"password","passphrase","passwd","pwd=","secret","api_key","api-key","api key",
        "bearer ","private key","recovery code","access token","otp","token","验证码","一次性代码","密码","私钥","口令","密钥","恢复码","助记词","ghp_","github_pat_","xoxb-","sk-","akia"};
    static boolean save(String s) {
        if(!Wire.allowed(s)) return false;
        String trimmed=s.trim(), lower=trimmed.toLowerCase(Locale.ROOT);
        if(trimmed.isEmpty()) return false;
        for(String marker:MARKERS) if(lower.contains(marker)) return false;
        int digits=0, letters=0, other=0, dots=0; boolean gap=false;
        for(int i=0;i<trimmed.length();) {
            int cp=trimmed.codePointAt(i); i+=Character.charCount(cp);
            if(Character.isDigit(cp)) digits++;
            else if(Character.isSpaceChar(cp) || Character.isWhitespace(cp)) gap=true;
            else if(Character.isLetter(cp)) letters++;
            else { other++; if(cp=='.') dots++; }
        }
        if(digits>=4 && digits<=10 && letters==0 && other==0) return false;
        return gap || trimmed.length()<8 || trimmed.length()>512 ||
            !((digits>0 && letters>0 && (trimmed.length()>=20 || other>0)) || (trimmed.startsWith("eyJ") && dots>=2));
    }
}
